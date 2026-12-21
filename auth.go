package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

func randomKey() string      { var b [32]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

// правильная практика - хранить хэш токена

func (s *store) initAdmin(ctx context.Context) error {
	db := s.db.WithContext(ctx)

	// ищем админа без пароля в таблице юзерс
	q := "role='admin' AND password_hash IS NULL AND name='Администратор'"
	var n int64
	if err := db.Model(&user{}).Where(q).Count(&n).Error; err != nil || n == 0 {
		return err
	}
	pass := os.Getenv("ADMIN_PASSWORD")
	if pass == "" {
		pass = randomKey()[:20]
	}
	if utf8.RuneCountInString(pass) < 8 {
		return errors.New("ADMIN_PASSWORD должен содержать минимум 8 символов")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	res := db.Model(&user{}).Where(q).Update("password_hash", string(hash))
	if res.Error == nil && res.RowsAffected == 1 && os.Getenv("ADMIN_PASSWORD") == "" {
		fmt.Println("Первый запуск. Сохраните пароль для входа под именем Администратор:", pass)
	}
	return res.Error
}
func (a api) auth(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, Password string }
	if !readJSON(w, r, &in) {
		writeError(w, 400, "Проверьте данные.")
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || strings.ContainsRune(in.Name, 0) || utf8.RuneCountInString(in.Name) > 40 || utf8.RuneCountInString(in.Password) < 8 || len(in.Password) > 72 {
		writeError(w, 400, "Логин до 40 символов. Пароль от 8 символов до 72 байт.")
		return
	}
	db := a.store.db.WithContext(r.Context())
	u := user{Name: in.Name, Role: "student"}
	status := 200
	if r.URL.Path == "/api/register" {
		status = 201
		b, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
		if err != nil {
			internalError(w, err)
			return
		}
		u.PasswordHash = string(b)
	} else {
		// ищем позльзователя по имени
		err := db.Where("name = ?", in.Name).First(&u).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			internalError(w, err)
			return
		}
		if err != nil || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(in.Password)) != nil {
			writeError(w, 401, "Неверный логин или пароль.")
			return
		}
	}
	token := randomKey()
	//транзакция на 3 операции - новый юзер, удалить его истёкшие сессии, новая сессия юзера
	err := db.Transaction(func(tx *gorm.DB) error {
		if status == 201 {
			if err := tx.Create(&u).Error; err != nil {
				return err
			}
		}
		if err := tx.Exec("DELETE FROM sessions WHERE expires_at <= now()").Error; err != nil {
			return err
		}
		return tx.Exec("INSERT INTO sessions VALUES (?,?,now()+interval '24 hours')", digest(token), u.ID).Error
	})

	// инф об ошибке
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		writeError(w, 409, "Логин занят.")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	sessionCookie(w, r, token, 86400)
	writeJSON(w, status, u)
}

func sessionCookie(w http.ResponseWriter, r *http.Request, t string, age int) {
	http.SetCookie(w, &http.Cookie{Name: "booking_session", Value: t, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: age})
}

func (a api) logout(w http.ResponseWriter, r *http.Request) {
	if c, e := r.Cookie("booking_session"); e == nil {
		if err := a.store.db.WithContext(r.Context()).Exec("DELETE FROM sessions WHERE token_hash=?", digest(c.Value)).Error; err != nil {
			internalError(w, err)
			return
		}
	}
	sessionCookie(w, r, "", -1)
	w.WriteHeader(204)
}

type actorKey struct{}

func (a api) withProfile(next func(http.ResponseWriter, *http.Request, user)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, e := r.Cookie("booking_session")
		if e != nil || len(c.Value) != 64 {
			writeError(w, 401, "Войдите в аккаунт.")
			return
		}
		var u user
		err := a.store.db.WithContext(r.Context()).Joins("JOIN sessions s ON s.user_id=users.id").Where("s.token_hash=? AND s.expires_at>now()", digest(c.Value)).First(&u).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeError(w, 401, "Войдите в аккаунт.")
			return
		}
		if err != nil {
			internalError(w, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), actorKey{}, u.ID)), u)
	}
}
func (a api) me(w http.ResponseWriter, r *http.Request, u user) { writeJSON(w, 200, u) }

type event struct {
	ID                                         int64
	Actor, Action, TableName, OldData, NewData string
	CreatedAt                                  time.Time
}

func (a api) journal(w http.ResponseWriter, r *http.Request) {
	rows := []event{}
	err := a.store.db.WithContext(r.Context()).Raw("SELECT " +
		"l.id," +
		"coalesce(u.name,'Система') " +
		"actor,action,table_name, " +
		"old_data::text," +
		"new_data::text," +
		"l.created_at " +
		"FROM audit_logs l " +
		"LEFT JOIN users u ON u.id=l.user_id " +
		"ORDER BY l.id DESC " +
		"LIMIT 100").Scan(&rows).Error
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, 200, rows)
}
