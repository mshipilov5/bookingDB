package main

import (
	"context"
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestQueryShapes(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=localhost dbname=test"), &gorm.Config{DryRun: true, DisableAutomaticPing: true, SkipDefaultTransaction: true})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	query := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		return tx.Create(&gear{RoomID: 1, EquipmentID: 2, Quantity: 5})
	})
	if !strings.Contains(query, `"room_equipment"`) || strings.Contains(query, `"name"`) {
		t.Fatal(query)
	}
	var sql string
	err = db.Callback().Query().After("gorm:query").Register("test:sql", func(tx *gorm.DB) { sql = tx.Statement.SQL.String() })
	if err != nil {
		t.Fatal(err)
	}
	s := store{db: db}
	start := nextMonday()
	if _, err := s.availableRooms(context.Background(), start, start.AddDate(0, 0, 1), 10, "Главный корпус", []int64{1, 3}); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"building=", "room_equipment", "GROUP BY", "HAVING", "NOT EXISTS", "tstzrange", "deleted_at"} {
		if !strings.Contains(sql, part) {
			t.Fatalf("missing %s in %s", part, sql)
		}
	}
	t.Log(sql)
}
