package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"gorm.io/gorm"
)

//go:embed web/*
var assets embed.FS

type api struct {
	store *store
}

type bookingRequest struct {
	RoomID    int64     `json:"roomId"`
	StartsAt  time.Time `json:"startsAt"`
	EndsAt    time.Time `json:"endsAt"`
	Attendees int       `json:"attendees"`
}

func newHandler(store *store) http.Handler {
	a := api{store: store}
	web, _ := fs.Sub(assets, "web")

	routes := http.NewServeMux()
	routes.HandleFunc("POST /api/login", a.auth)
	routes.HandleFunc("POST /api/register", a.auth)
	routes.HandleFunc("POST /api/logout", a.logout)
	routes.HandleFunc("GET /api/me", a.withProfile(a.me))
	routes.HandleFunc("GET /api/catalog", a.catalog)
	routes.HandleFunc("GET /api/admin/journal", a.withAdmin(a.journal))
	routes.HandleFunc("PUT /api/admin/rooms/{id}/equipment", a.withAdmin(a.editGear))
	routes.HandleFunc("GET /api/rooms", a.listRooms)
	routes.HandleFunc("GET /api/bookings", a.withProfile(a.listBookings))
	routes.HandleFunc("POST /api/bookings", a.withProfile(a.createBooking))
	routes.HandleFunc("POST /api/bookings/{id}/cancel", a.withProfile(a.cancelBooking))
	routes.HandleFunc("GET /api/admin/rooms", a.withAdmin(a.listAdminRooms))
	routes.HandleFunc("POST /api/admin/rooms", a.withAdmin(a.createRoom))
	routes.HandleFunc("DELETE /api/admin/rooms/{id}", a.withAdmin(a.deleteRoom))

	mux := http.NewServeMux()
	mux.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")                    //чтобы не кэшировал
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second) //на каждый апи запрос
		defer cancel()
		routes.ServeHTTP(w, r.WithContext(ctx))
	}))
	static := http.FileServerFS(web)
	mux.Handle("GET /{$}", static)
	mux.Handle("GET /app.js", static)
	mux.Handle("GET /styles.css", static)
	return mux
}

func (a api) listRooms(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	start, startErr := time.Parse(time.RFC3339, query.Get("startsAt"))
	end, endErr := time.Parse(time.RFC3339, query.Get("endsAt"))
	attendees, attendeesErr := strconv.Atoi(query.Get("attendees"))
	if startErr != nil || endErr != nil || attendeesErr != nil {
		writeError(w, http.StatusBadRequest, "Укажите время в формате RFC 3339 и число участников.")
		return
	}
	if message := validateSlot(start, end, attendees); message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}
	ids := []int64{}
	seen := map[int64]bool{}
	for _, v := range query["equipment"] {
		id, e := strconv.ParseInt(v, 10, 64)
		if e != nil || id < 1 {
			writeError(w, 400, "Некорректное оборудование.")
			return
		}
		// дубликаты
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	rooms, err := a.store.availableRooms(r.Context(), start, end, attendees, query.Get("building"), ids)
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rooms)
}

func (a api) listBookings(w http.ResponseWriter, r *http.Request, profile user) {
	bookings, err := a.store.bookings(r.Context(), profile.ID)
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bookings)
}

func (a api) createBooking(w http.ResponseWriter, r *http.Request, profile user) {
	var request bookingRequest
	if !readJSON(w, r, &request) {
		writeError(w, http.StatusBadRequest, "Некорректные данные бронирования.")
		return
	}
	if message := validateSlot(request.StartsAt, request.EndsAt, request.Attendees); message != "" {
		writeError(w, http.StatusBadRequest, message)
		return
	}
	if request.RoomID < 1 {
		writeError(w, http.StatusBadRequest, "Выберите аудиторию.")
		return
	}

	item := booking{
		RoomID:    request.RoomID,
		UserID:    profile.ID,
		StartsAt:  request.StartsAt.UTC(),
		EndsAt:    request.EndsAt.UTC(),
		Attendees: request.Attendees,
	}
	err := a.store.createBooking(r.Context(), &item)
	switch {
	case errors.Is(err, errBookingConflict):
		writeError(w, http.StatusConflict, "Это время уже занято. Выберите другую аудиторию или интервал.")
	case errors.Is(err, errRoomCapacity):
		writeError(w, http.StatusBadRequest, "В аудитории недостаточно мест.")
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(w, http.StatusNotFound, "Аудитория не найдена.")
	case err != nil:
		internalError(w, err)
	default:
		writeJSON(w, http.StatusCreated, item)
	}
}

func (a api) cancelBooking(w http.ResponseWriter, r *http.Request, profile user) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "Некорректный номер брони.")
		return
	}
	err = a.store.cancelBooking(r.Context(), profile.ID, id)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(w, http.StatusNotFound, "Бронь не найдена.")
	case err != nil:
		internalError(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target) == nil && decoder.Decode(&struct{}{}) == io.EOF //2 что данные кончились
}

var moscow = time.FixedZone("MSK", 3*60*60)

func validateSlot(start, end time.Time, attendees int) string {
	localStart := start.In(moscow)
	year, month, day := localStart.Date()
	closing := time.Date(year, month, day, 19, 0, 0, 0, moscow)
	switch {
	case start.IsZero() || end.IsZero() || !end.After(start):
		return "Окончание должно быть позже начала."
	case !start.After(time.Now()):
		return "Начало должно быть в будущем."
	case localStart.Weekday() == time.Sunday:
		return "По воскресеньям аудитории закрыты. Выберите другой день."
	case localStart.Hour() < 8 || end.After(closing):
		return "Выберите время в пределах одного дня с 08:00 до 19:00 по Москве."
	case attendees < 1 || attendees > 2147483647:
		return "Укажите корректное число участников."
	default:
		return ""
	}
}

func internalError(w http.ResponseWriter, err error) {
	slog.Error("ошибка API", "error", err)
	writeError(w, http.StatusInternalServerError, "Не удалось выполнить запрос. Попробуйте ещё раз.")
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		slog.Error("ошибка записи HTTP-ответа", "error", err)
	}
}
