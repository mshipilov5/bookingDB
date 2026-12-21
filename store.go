package main

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

//go:embed migrations/001_initial.sql
var initialMigration string

//go:embed migrations/002_room_admin.sql
var roomAdminMigration string

//go:embed migrations/003_access.sql
var accessMigration string

const roleAdmin = "admin"

var (
	errBookingConflict = errors.New("пересечение бронирований")
	errRoomCapacity    = errors.New("в аудитории недостаточно мест")
	errRoomExists      = errors.New("аудитория уже существует")
)

type store struct {
	db   *gorm.DB
	pool *sql.DB
}

type user struct {
	PasswordHash string `json:"-"`
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Role         string `json:"role"`
}

type room struct {
	Equipment []gear         `gorm:"foreignKey:RoomID" json:"equipment"`
	ID        int64          `json:"id"`
	Building  string         `json:"building"`
	Number    string         `json:"number"`
	Capacity  int            `json:"capacity"`
	DeletedAt gorm.DeletedAt `json:"-"`
}

type booking struct {
	ID          int64      `json:"id"`
	RoomID      int64      `json:"roomId"`
	UserID      int64      `json:"userId"`
	StartsAt    time.Time  `json:"startsAt"`
	EndsAt      time.Time  `json:"endsAt"`
	Attendees   int        `json:"attendees"`
	CancelledAt *time.Time `json:"cancelledAt"`
	Room        room       `json:"room" gorm:"foreignKey:RoomID"`
}

func openStore(ctx context.Context, dsn string) (*store, error) {
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		DisableAutomaticPing: true, // выключим чтобы потом с таймаутом из ctx сделать
		Logger:               logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("настройка PostgreSQL: %w", err)
	}
	pool, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("пул PostgreSQL: %w", err)
	}
	pool.SetMaxOpenConns(10)
	pool.SetMaxIdleConns(5)
	pool.SetConnMaxLifetime(30 * time.Minute)

	if err := pool.PingContext(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("подключение к PostgreSQL: %w", err)
	}
	if err := migrate(ctx, db); err != nil {
		pool.Close()
		return nil, fmt.Errorf("миграция PostgreSQL: %w", err)
	}
	return &store{db: db, pool: pool}, nil
}

func migrate(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// рекомендательная блокировка до завершения транзакци
		if err := tx.Exec("SELECT pg_advisory_xact_lock(617484741)").Error; err != nil {
			return err
		}
		if err := tx.Exec("CREATE TABLE IF NOT EXISTS schema_migrations (version integer PRIMARY KEY)").Error; err != nil {
			return err
		}
		migrations := []struct {
			version int
			sql     string
		}{{1, initialMigration}, {2, roomAdminMigration}, {3, accessMigration}}
		for _, migration := range migrations {
			var applied bool
			query := "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = ?)"
			if err := tx.Raw(query, migration.version).Scan(&applied).Error; err != nil {
				return err
			}
			if applied {
				continue
			}
			if err := tx.Exec(migration.sql).Error; err != nil {
				return fmt.Errorf("версия %d: %w", migration.version, err)
			}
			if err := tx.Exec("INSERT INTO schema_migrations (version) VALUES (?)", migration.version).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *store) users(ctx context.Context) ([]user, error) {
	users := make([]user, 0)
	err := s.db.WithContext(ctx).Order("id").Find(&users).Error
	return users, err
}

func (s *store) user(ctx context.Context, id int64) (user, error) {
	var profile user
	err := s.db.WithContext(ctx).First(&profile, id).Error
	return profile, err
}

func (s *store) rooms(ctx context.Context) ([]room, error) {
	rooms := make([]room, 0)
	err := withGear(s.db.WithContext(ctx)).Order("building, number").Find(&rooms).Error
	return rooms, err
}

func (s *store) createRoom(ctx context.Context, item *room) error {
	err := s.roomChange(ctx, func(tx *gorm.DB) error {
		if err := tx.Omit("Equipment").Create(item).Error; err != nil {
			return err
		}
		return setGear(tx, item.ID, item.Equipment)
	})
	var pgErr *pgconn.PgError
	// 23505 нарушение уникальности
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "rooms_active_building_number" {
		return errRoomExists
	}
	return err
}

func (s *store) deleteRoom(ctx context.Context, id int64) error {
	return s.roomChange(ctx, func(tx *gorm.DB) error {
		result := tx.Delete(&room{}, id)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

func (s *store) availableRooms(ctx context.Context, startsAt, endsAt time.Time, attendees int, building string, ids []int64) ([]room, error) {
	db := s.db.WithContext(ctx)
	booked := db.Table("bookings").Select("1").
		Where("bookings.room_id = rooms.id AND cancelled_at IS NULL").
		// '[)' как границы интервала
		Where("tstzrange(starts_at, ends_at, '[)') && tstzrange(?, ?, '[)')", startsAt, endsAt)

	rooms := make([]room, 0)
	q := withGear(db)
	if building != "" {
		q = q.Where("building=?", building)
	}
	if len(ids) > 0 {
		match := db.Table("room_equipment").Select("room_id").Where("equipment_id IN ?", ids).Group("room_id").Having("count(*)=?", len(ids))
		q = q.Where("rooms.id IN (?)", match)
	}
	err := q.Where("capacity >= ?", attendees).
		Where("NOT EXISTS (?)", booked).
		Order("building, number").
		Find(&rooms).Error
	return rooms, err
}

func (s *store) bookings(ctx context.Context, userID int64) ([]booking, error) {
	bookings := make([]booking, 0)
	err := s.db.WithContext(ctx).Preload("Room", func(db *gorm.DB) *gorm.DB {
		return db.Unscoped()
	}).
		Where("user_id = ?", userID).
		Order("starts_at DESC, id DESC").
		Find(&bookings).Error
	return bookings, err
}

func (s *store) createBooking(ctx context.Context, item *booking) error {
	var selected room
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Deleting a room must wait for an in-progress booking to commit.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&selected, item.RoomID).Error; err != nil {
			return err
		}
		if item.Attendees > selected.Capacity {
			return errRoomCapacity
		}
		return tx.Omit("Room").Create(item).Error
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23P01" && pgErr.ConstraintName == "bookings_no_overlap" {
		return errBookingConflict
	}
	if err != nil {
		return err
	}
	item.Room = selected
	return nil
}

func (s *store) cancelBooking(ctx context.Context, userID, bookingID int64) error {
	db := s.db.WithContext(ctx)
	result := db.Model(&booking{}).
		Where("id = ? AND user_id = ? AND cancelled_at IS NULL", bookingID, userID).
		Update("cancelled_at", gorm.Expr("CURRENT_TIMESTAMP"))
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}

	var existing booking
	return db.Where("user_id = ?", userID).First(&existing, bookingID).Error
}
