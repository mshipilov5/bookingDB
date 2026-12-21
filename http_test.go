package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHomeAndBadRequests(t *testing.T) {
	handler := newHandler(nil)
	cases := []struct {
		method string
		path   string
		status int
		text   string
	}{
		{http.MethodGet, "/", 200, "Найти аудиторию"},
		{http.MethodGet, "/app.js", 200, "loadRooms"},
		{http.MethodGet, "/styles.css", 200, ".room-card"},
		{http.MethodGet, "/api/rooms", 400, "RFC 3339"},
		{http.MethodPost, "/api/bookings", 401, "Войдите"},
		{http.MethodGet, "/api/admin/rooms", 401, "Войдите"},
		{http.MethodPost, "/api/admin/rooms", 401, "Войдите"},
		{http.MethodDelete, "/api/admin/rooms/1", 401, "Войдите"},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			response := call(handler, tc.method, tc.path, 0, nil)
			if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.text) {
				t.Fatalf("status %d, want %d with body containing %q", response.Code, tc.status, tc.text)
			}
		})
	}
}

func nextMonday() time.Time {
	now := time.Now().In(moscow)
	year, month, day := now.Date()
	daysAhead := 7 - (int(now.Weekday())+6)%7
	return time.Date(year, month, day+daysAhead, 8, 0, 0, 0, moscow)
}

func TestRoomHours(t *testing.T) {
	open := nextMonday()
	closeTime := open.Add(11 * time.Hour)
	saturday := open.AddDate(0, 0, 5)
	sunday := open.AddDate(0, 0, 6)
	for _, tc := range []struct {
		name       string
		start, end time.Time
		valid      bool
	}{
		{"full day", open, closeTime, true},
		{"Saturday", saturday, saturday.Add(time.Hour), true},
		{"UTC input", open.UTC(), closeTime.UTC(), true},
		{"before opening", open.Add(-time.Second), closeTime, false},
		{"after closing", open, closeTime.Add(time.Nanosecond), false},
		{"start at closing", closeTime, closeTime.Add(time.Minute), false},
		{"Sunday", sunday, sunday.Add(time.Hour), false},
		{"one week", open, open.AddDate(0, 0, 7), false},
		{"next morning", open, open.AddDate(0, 0, 1).Add(time.Hour), false},
		{"zero duration", open, open, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message := validateSlot(tc.start, tc.end, 1)
			if (message == "") != tc.valid {
				t.Fatalf("valid = %v, want %v, message %q", message == "", tc.valid, message)
			}
			if tc.valid {
				return
			}
			query := url.Values{
				"startsAt":  {tc.start.Format(time.RFC3339Nano)},
				"endsAt":    {tc.end.Format(time.RFC3339Nano)},
				"attendees": {"1"},
			}
			response := call(newHandler(nil), http.MethodGet, "/api/rooms?"+query.Encode(), 0, nil)
			requireStatus(t, response, http.StatusBadRequest)
			input := bookingRequest{RoomID: 1, StartsAt: tc.start, EndsAt: tc.end, Attendees: 1}
			body, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/api/bookings", bytes.NewReader(body))
			response = httptest.NewRecorder()
			api{}.createBooking(response, request, user{ID: 1})
			requireStatus(t, response, http.StatusBadRequest)
		})
	}
}

func TestBookingFlowPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	store := openTestStore(t, ctx)

	profiles, err := store.users(ctx)
	if err != nil || len(profiles) < 2 {
		t.Fatalf("need two demo profiles, got %v, %v", profiles, err)
	}

	db := store.db.WithContext(ctx)
	building := fmt.Sprintf("TestBookingFlow-%d", time.Now().UnixNano())
	rooms := []room{
		{Building: building, Number: "305", Capacity: 12},
		{Building: building, Number: "306", Capacity: 12},
	}
	if err := db.Create(&rooms).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		ids := []int64{rooms[0].ID, rooms[1].ID}
		if err := store.db.Where("room_id IN ?", ids).Delete(&booking{}).Error; err != nil {
			t.Errorf("clean up test bookings: %v", err)
		}
		if err := store.db.Unscoped().Delete(&room{}, ids).Error; err != nil {
			t.Errorf("clean up test rooms: %v", err)
		}
	}()

	handler := newHandler(store)
	begin := nextMonday()
	inputs := []bookingRequest{
		{RoomID: rooms[0].ID, StartsAt: begin, EndsAt: begin.Add(time.Hour), Attendees: 4},
		{RoomID: rooms[0].ID, StartsAt: begin.Add(30 * time.Minute), EndsAt: begin.Add(90 * time.Minute), Attendees: 4},
	}

	var responses [2]*httptest.ResponseRecorder
	var requests sync.WaitGroup
	start := make(chan struct{})
	for i, input := range inputs {
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		requests.Add(1)
		go func() {
			defer requests.Done()
			<-start
			responses[i] = call(handler, http.MethodPost, "/api/bookings", profiles[i].ID, body)
		}()
	}
	close(start)
	requests.Wait()

	winner := 0
	if responses[1].Code == http.StatusCreated {
		winner = 1
	}
	loser := 1 - winner
	requireStatus(t, responses[winner], http.StatusCreated)
	requireStatus(t, responses[loser], http.StatusConflict)

	var confirmed booking
	if err := json.Unmarshal(responses[winner].Body.Bytes(), &confirmed); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&booking{}).Where("room_id = ?", rooms[0].ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("want exactly one stored booking, got %d, %v", count, err)
	}

	slot := inputs[loser]
	if appearsInSearch(t, handler, slot, rooms[0].ID) {
		t.Fatal("booked room appeared in availability search")
	}
	if !appearsInSearch(t, handler, slot, rooms[1].ID) {
		t.Fatal("second room did not appear in availability search")
	}
	adjacent := slot
	adjacent.StartsAt = confirmed.EndsAt
	adjacent.EndsAt = confirmed.EndsAt.Add(time.Hour)
	if !appearsInSearch(t, handler, adjacent, rooms[0].ID) {
		t.Fatal("room was unavailable immediately after a booking")
	}

	otherRoom := slot
	otherRoom.RoomID = rooms[1].ID
	requireStatus(t, createInTest(t, handler, profiles[loser].ID, otherRoom), http.StatusCreated)

	cancelPath := fmt.Sprintf("/api/bookings/%d/cancel", confirmed.ID)
	requireStatus(t, call(handler, http.MethodPost, cancelPath, profiles[loser].ID, nil), http.StatusNotFound)
	requireStatus(t, call(handler, http.MethodPost, cancelPath, profiles[winner].ID, nil), http.StatusNoContent)
	requireStatus(t, call(handler, http.MethodPost, cancelPath, profiles[winner].ID, nil), http.StatusNoContent)

	history := call(handler, http.MethodGet, "/api/bookings", profiles[winner].ID, nil)
	requireStatus(t, history, http.StatusOK)
	var items []booking
	if err := json.Unmarshal(history.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range items {
		if item.ID == confirmed.ID {
			found = item.CancelledAt != nil && item.Room.ID == rooms[0].ID
			break
		}
	}
	if !found {
		t.Fatal("cancelled booking is missing from history")
	}
	requireStatus(t, createInTest(t, handler, profiles[loser].ID, slot), http.StatusCreated)
}

func TestAdminRoomsPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	store := openTestStore(t, ctx)
	profiles, err := store.users(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var adminID, studentID int64
	for _, profile := range profiles {
		if profile.Role == roleAdmin {
			adminID = profile.ID
		} else {
			studentID = profile.ID
		}
	}
	if adminID == 0 || studentID == 0 {
		t.Fatal("expected an admin and a student")
	}

	handler := newHandler(store)
	path := "/api/admin/rooms"
	building := fmt.Sprintf("TestAdminRooms-%d", time.Now().UnixNano())
	body, err := json.Marshal(roomRequest{Building: building, Number: "305", Capacity: 12})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		rooms := store.db.Unscoped().Model(&room{}).Select("id").Where("building = ?", building)
		if err := store.db.Where("room_id IN (?)", rooms).Delete(&booking{}).Error; err != nil {
			t.Errorf("clean up test bookings: %v", err)
		}
		if err := store.db.Unscoped().Where("building = ?", building).Delete(&room{}).Error; err != nil {
			t.Errorf("clean up test rooms: %v", err)
		}
	}()

	requireStatus(t, call(handler, http.MethodGet, path, studentID, nil), http.StatusForbidden)
	requireStatus(t, call(handler, http.MethodPost, path, studentID, body), http.StatusForbidden)
	requireStatus(t, call(handler, http.MethodPost, path, adminID, []byte(`{"building":"Test","number":"305","capacity":0}`)), http.StatusBadRequest)

	created := call(handler, http.MethodPost, path, adminID, body)
	requireStatus(t, created, http.StatusCreated)
	requireStatus(t, call(handler, http.MethodPost, path, adminID, body), http.StatusConflict)
	var newRoom room
	if err := json.Unmarshal(created.Body.Bytes(), &newRoom); err != nil {
		t.Fatal(err)
	}
	details := fmt.Sprintf("%s/%d", path, newRoom.ID)
	requireStatus(t, call(handler, http.MethodDelete, details, studentID, nil), http.StatusForbidden)
	listed := call(handler, http.MethodGet, path, adminID, nil)
	requireStatus(t, listed, http.StatusOK)
	if !strings.Contains(listed.Body.String(), building) {
		t.Fatal("created room missing from the catalog")
	}

	start := nextMonday()
	slot := bookingRequest{RoomID: newRoom.ID, StartsAt: start, EndsAt: start.Add(time.Hour), Attendees: 4}
	if !appearsInSearch(t, handler, slot, newRoom.ID) {
		t.Fatal("created room missing from search")
	}
	requireStatus(t, createInTest(t, handler, studentID, slot), http.StatusCreated)
	requireStatus(t, call(handler, http.MethodDelete, details, adminID, nil), http.StatusNoContent)
	requireStatus(t, call(handler, http.MethodDelete, details, adminID, nil), http.StatusNotFound)
	requireStatus(t, createInTest(t, handler, studentID, slot), http.StatusNotFound)
	listed = call(handler, http.MethodGet, path, adminID, nil)
	requireStatus(t, listed, http.StatusOK)
	if strings.Contains(listed.Body.String(), building) {
		t.Fatal("deleted room still in the admin catalog")
	}
	// Search a separate interval so the existing booking cannot hide a deleted room.
	slot.StartsAt, slot.EndsAt = slot.EndsAt, slot.EndsAt.Add(time.Hour)
	if appearsInSearch(t, handler, slot, newRoom.ID) {
		t.Fatal("deleted room still in search")
	}

	history := call(handler, http.MethodGet, "/api/bookings", studentID, nil)
	requireStatus(t, history, http.StatusOK)
	var bookings []booking
	if err := json.Unmarshal(history.Body.Bytes(), &bookings); err != nil {
		t.Fatal(err)
	}
	for _, booking := range bookings {
		if booking.Room.ID == newRoom.ID {
			requireStatus(t, call(handler, http.MethodPost, path, adminID, body), http.StatusCreated)
			return
		}
	}
	t.Fatal("existing booking lost the deleted room details")
}

var testSecret = randomKey()

func openTestStore(t *testing.T, ctx context.Context) *store {
	t.Helper()
	dsn := os.Getenv("BOOKINGDB_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set BOOKINGDB_TEST_DATABASE_URL to run against PostgreSQL")
	}
	store, err := openStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.pool.Close() })
	users, err := store.users(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range users {
		key := digest(digest(testSecret + strconv.FormatInt(u.ID, 10)))
		if err := store.db.Exec("INSERT INTO sessions VALUES (?,?,now()+interval '1 hour')", key, u.ID).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.db.Exec("DELETE FROM sessions WHERE token_hash=?", key) })
	}
	return store
}

func call(handler http.Handler, method, path string, userID int64, body []byte) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, bytes.NewReader(body))
	if userID > 0 {
		request.AddCookie(&http.Cookie{Name: "booking_session", Value: digest(testSecret + strconv.FormatInt(userID, 10))})
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func requireStatus(t *testing.T, response *httptest.ResponseRecorder, status int) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("status %d, want %d; body: %s", response.Code, status, response.Body)
	}
}

func createInTest(t *testing.T, handler http.Handler, userID int64, input bookingRequest) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return call(handler, http.MethodPost, "/api/bookings", userID, body)
}

func appearsInSearch(t *testing.T, handler http.Handler, slot bookingRequest, roomID int64) bool {
	t.Helper()
	query := url.Values{
		"startsAt":  {slot.StartsAt.Format(time.RFC3339)},
		"endsAt":    {slot.EndsAt.Format(time.RFC3339)},
		"attendees": {strconv.Itoa(slot.Attendees)},
	}
	response := call(handler, http.MethodGet, "/api/rooms?"+query.Encode(), 0, nil)
	requireStatus(t, response, http.StatusOK)
	var rooms []room
	if err := json.Unmarshal(response.Body.Bytes(), &rooms); err != nil {
		t.Fatal(err)
	}
	for _, room := range rooms {
		if room.ID == roomID {
			return true
		}
	}
	return false
}

func TestSessionAndCatalogPostgres(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s := openTestStore(t, ctx)
	h := newHandler(s)
	name := "test-" + randomKey()[:14]
	defer s.db.Where("name=?", name).Delete(&user{})
	body, _ := json.Marshal(map[string]string{"name": name, "password": "test-test-1234"})
	registered := call(h, "POST", "/api/register", 0, body)
	requireStatus(t, registered, 201)
	if strings.Contains(registered.Body.String(), "password") {
		t.Fatal("password returned")
	}
	requireStatus(t, call(h, "POST", "/api/register", 0, body), 409)
	cookie := registered.Result().Cookies()[0]
	act := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	requireStatus(t, act("GET", "/api/me"), 200)
	requireStatus(t, act("GET", "/api/admin/journal"), 403)
	requireStatus(t, act("POST", "/api/logout"), 204)
	requireStatus(t, act("GET", "/api/me"), 401)
	requireStatus(t, call(h, "POST", "/api/login", 0, body), 200)
	var admin user
	if err := s.db.First(&admin, "role=?", "admin").Error; err != nil {
		t.Fatal(err)
	}
	rm := room{Building: name, Number: "1", Capacity: 12, Equipment: []gear{{EquipmentID: 1, Quantity: 1}, {EquipmentID: 2, Quantity: 5}}}
	if err := s.createRoom(context.WithValue(ctx, actorKey{}, admin.ID), &rm); err != nil {
		t.Fatal(err)
	}
	defer s.db.Unscoped().Delete(&rm)
	check := func(expected int, ids ...int64) {
		start := nextMonday()
		rooms, err := s.availableRooms(ctx, start, start.Add(time.Hour), 4, name, ids)
		if err != nil || len(rooms) != expected || expected == 1 && len(rooms[0].Equipment) != 2 {
			t.Fatalf("rooms %v %v", rooms, err)
		}
	}
	check(1, 1, 2)
	check(0, 1, 3)
	path := fmt.Sprintf("/api/admin/rooms/%d/equipment", rm.ID)
	requireStatus(t, call(h, "PUT", path, admin.ID, []byte(`{"equipment":[{"id":3,"quantity":1}]}`)), 204)
	check(0, 1, 2)
	logs := call(h, "GET", "/api/admin/journal", admin.ID, nil)
	requireStatus(t, logs, 200)
	if !strings.Contains(logs.Body.String(), name) || !strings.Contains(logs.Body.String(), "room_equipment") {
		t.Fatal(logs.Body.String())
	}
}

func TestRejectImpersonation(t *testing.T) {
	h := newHandler(nil)
	r := httptest.NewRequest("GET", "/api/admin/journal", nil)
	r.Header.Set("X-Demo-User", "3")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	requireStatus(t, w, 401)
	requireStatus(t, call(h, "POST", "/api/register", 0, []byte(`{"name":"a","password":"abcdefgh","role":"admin"}`)), 400)
	requireStatus(t, call(h, "POST", "/api/register", 0, []byte(`{"name":"a","password":"a"}`)), 400)
}
