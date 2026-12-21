package main

import (
	"context"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"net/http"
	"strconv"
)

type gear struct {
	RoomID      int64  `json:"-"`
	EquipmentID int64  `json:"id"`
	Quantity    int    `json:"quantity"`
	Name        string `gorm:"->" json:"name"`
}

func (gear) TableName() string { return "room_equipment" }
func withGear(db *gorm.DB) *gorm.DB {
	return db.Preload("Equipment", func(d *gorm.DB) *gorm.DB {
		return d.Select("room_equipment.*,e.name").Joins("JOIN equipment e ON e.id=room_equipment.equipment_id").Order("e.id")
	})
}
func (a api) catalog(w http.ResponseWriter, r *http.Request) {
	db := a.store.db.WithContext(r.Context())
	buildings := []string{}
	items := []struct {
		ID   int64
		Name string
	}{}
	if e := db.Model(&room{}).Distinct("building").Order("building").Pluck("building", &buildings).Error; e != nil {
		internalError(w, e)
		return
	}
	if e := db.Table("equipment").Order("id").Find(&items).Error; e != nil {
		internalError(w, e)
		return
	}
	writeJSON(w, 200, map[string]any{"buildings": buildings, "items": items})
}

var invalidGear = errors.New("Проверьте оборудование и количество.")

func (s *store) roomChange(ctx context.Context, fn func(*gorm.DB) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if id, ok := ctx.Value(actorKey{}).(int64); ok {
			if err := tx.Exec("SELECT set_config('booking.actor',?,true)", fmt.Sprint(id)).Error; err != nil {
				return err
			}
		}
		return fn(tx)
	})
}
func setGear(tx *gorm.DB, id int64, items []gear) error {
	seen := map[int64]bool{}
	for i, g := range items {
		if g.Quantity < 1 || g.Quantity > 10000 || g.EquipmentID < 1 || seen[g.EquipmentID] {
			return invalidGear
		}
		seen[g.EquipmentID] = true
		items[i].RoomID = id
	}
	if len(items) > 0 {
		var count int64
		ids := []int64{}
		for k := range seen {
			ids = append(ids, k)
		}
		if err := tx.Table("equipment").Where("id IN ?", ids).Count(&count).Error; err != nil {
			return err
		}
		if int(count) != len(items) {
			return invalidGear
		}
	}
	if err := tx.Where("room_id=?", id).Delete(&gear{}).Error; err != nil {
		return err
	}
	if len(items) > 0 {
		return tx.Create(&items).Error
	}
	return nil
}
func (a api) editGear(w http.ResponseWriter, r *http.Request) {
	var in struct{ Equipment []gear }
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 || !readJSON(w, r, &in) || in.Equipment == nil {
		writeError(w, 400, invalidGear.Error())
		return
	}
	err = a.store.roomChange(r.Context(), func(tx *gorm.DB) error {
		var rm room
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&rm, id).Error; e != nil {
			return e
		}
		return setGear(tx, id, in.Equipment)
	})
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(w, 404, "Аудитория удалена.")
	case errors.Is(err, invalidGear):
		writeError(w, 400, err.Error())
	case err != nil:
		internalError(w, err)
	default:
		w.WriteHeader(204)
	}
}
