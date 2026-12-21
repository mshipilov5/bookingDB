package main

import (
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
)

type roomRequest struct {
	Equipment []gear `json:"equipment"`
	Building  string `json:"building"`
	Number    string `json:"number"`
	Capacity  int    `json:"capacity"`
}

func (a api) withAdmin(next http.HandlerFunc) http.HandlerFunc {
	return a.withProfile(func(w http.ResponseWriter, r *http.Request, profile user) {
		if profile.Role != roleAdmin {
			writeError(w, http.StatusForbidden, "Управление аудиториями доступно администратору.")
			return
		}
		next(w, r)
	})
}

func (a api) listAdminRooms(w http.ResponseWriter, r *http.Request) {
	rooms, err := a.store.rooms(r.Context())
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rooms)
}

func (a api) createRoom(w http.ResponseWriter, r *http.Request) {
	var request roomRequest
	if !readJSON(w, r, &request) {
		writeError(w, http.StatusBadRequest, "Некорректные данные аудитории.")
		return
	}

	item := room{Equipment: request.Equipment,
		Building: strings.TrimSpace(request.Building),
		Number:   strings.TrimSpace(request.Number),
		Capacity: request.Capacity,
	}
	if item.Building == "" || utf8.RuneCountInString(item.Building) > 120 || strings.ContainsRune(item.Building, 0) {
		writeError(w, http.StatusBadRequest, "Введите название корпуса длиной до 120 символов.")
		return
	}
	if item.Number == "" || utf8.RuneCountInString(item.Number) > 30 || strings.ContainsRune(item.Number, 0) {
		writeError(w, http.StatusBadRequest, "Введите номер аудитории длиной до 30 символов.")
		return
	}
	if item.Capacity < 1 || item.Capacity > math.MaxInt32 {
		writeError(w, http.StatusBadRequest, "Укажите корректное число мест.")
		return
	}

	err := a.store.createRoom(r.Context(), &item)
	switch {
	case errors.Is(err, invalidGear):
		writeError(w, 400, err.Error())
	case errors.Is(err, errRoomExists):
		writeError(w, http.StatusConflict, "В этом корпусе уже есть аудитория с таким номером.")
	case err != nil:
		internalError(w, err)
	default:
		writeJSON(w, http.StatusCreated, item)
	}
}

func (a api) deleteRoom(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "Некорректный идентификатор аудитории.")
		return
	}

	err = a.store.deleteRoom(r.Context(), id)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(w, http.StatusNotFound, "Аудитория не найдена.")
	case err != nil:
		internalError(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
