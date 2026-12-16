package db

import (
	"context"
	"testing"
)

func TestV203MigrateLibraryScopes(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	d, err := Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"cd2:https://storage.test:1234", "cd2:http://storage.test:1234", "115:default"} {
		_, err := d.sqlDB.ExecContext(ctx, "INSERT INTO media_items(item_key,storage_scope) VALUES (?,?)", "scope:"+scope+"::work:/movies/ssis-001::jav:ssis-001", scope)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d, err = Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	items, total, err := d.QueryMediaItems(ctx, MediaFilter{})
	if err != nil || total != 3 {
		t.Fatalf("duplicate lost: %d %v", total, err)
	}
	counts := map[string]int{}
	for _, it := range items {
		counts[it.StorageScope]++
	}
	if counts["cd2:storage.test:1234"] != 2 || counts[""] != 1 {
		t.Fatalf("wrong migrated scopes: %+v", counts)
	}
}
