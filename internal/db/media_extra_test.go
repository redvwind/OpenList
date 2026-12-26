package db

import (
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestListMediaUserDataByItemsChunksIDs(t *testing.T) {
	db = openTestDB(t, "ol_")
	if err := db.AutoMigrate(&model.MediaUserData{}); err != nil {
		t.Fatal(err)
	}
	const count = 1201
	rows := make([]model.MediaUserData, count)
	ids := make([]uint, count)
	for i := range rows {
		rows[i] = model.MediaUserData{UserID: 7, ItemID: uint(i + 1)}
		ids[i] = uint(i + 1)
	}
	if err := db.CreateInBatches(&rows, 100).Error; err != nil {
		t.Fatal(err)
	}
	got, err := ListMediaUserDataByItems(7, ids)
	if err != nil || len(got) != count {
		t.Fatalf("rows=%d err=%v, want %d rows", len(got), err, count)
	}
	empty, err := ListMediaUserDataByItems(7, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty rows=%v err=%v", empty, err)
	}
}
