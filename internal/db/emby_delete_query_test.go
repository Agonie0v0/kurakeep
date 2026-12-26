package db

import (
	"context"
	"slices"
	"testing"
)

func TestFindMediaItemsUnderTargetDir(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)

	items := []*MediaItem{
		{
			ItemKey:    "k-exact",
			CategoryID: "cn",
			Title:      "Exact",
			TargetDir:  "/115/国产/91Tims",
		},
		{
			ItemKey:    "k-trailing",
			CategoryID: "cn",
			Title:      "TrailingSlash",
			TargetDir:  "/115/国产/91Tims/",
		},
		{
			ItemKey:    "k-child",
			CategoryID: "cn",
			Title:      "ChildDir",
			TargetDir:  "/115/国产/91Tims/288VIP",
		},
		{
			ItemKey:    "k-backslash-deep",
			CategoryID: "cn",
			Title:      "BackslashDeep",
			TargetDir:  `\115\国产\91Tims\288VIP\sub`,
		},
		{
			ItemKey:    "k-sibling-num",
			CategoryID: "cn",
			Title:      "Sibling2",
			TargetDir:  "/115/国产/91Tims2",
		},
		{
			ItemKey:    "k-sibling-cn",
			CategoryID: "cn",
			Title:      "SiblingCN",
			TargetDir:  "/115/国产/91Tims原版福利",
		},
		{
			ItemKey:    "k-sibling-cn-sub",
			CategoryID: "cn",
			Title:      "SiblingCNSub",
			TargetDir:  "/115/国产/91Tims原版福利/288VIP",
		},
		{
			ItemKey:    "k-wildcard-real",
			CategoryID: "cn",
			Title:      "WildcardReal",
			TargetDir:  "/115/国产/100%_test/ep1",
		},
		{
			ItemKey:    "k-wildcard-false",
			CategoryID: "cn",
			Title:      "WildcardFalse",
			TargetDir:  "/115/国产/100abcXtest/ep1",
		},
	}
	for _, it := range items {
		if err := database.UpsertMediaItem(ctx, it); err != nil {
			t.Fatalf("UpsertMediaItem %q: %v", it.ItemKey, err)
		}
	}

	// Empty or root paths must return an empty non-nil slice to avoid full-library scans.
	for _, unsafe := range []string{"", "   ", "/", "///", `\`, "."} {
		got, err := database.FindMediaItemsUnderTargetDir(ctx, unsafe)
		if err != nil {
			t.Fatalf("FindMediaItemsUnderTargetDir(%q) err = %v", unsafe, err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("FindMediaItemsUnderTargetDir(%q) = %#v, want empty non-nil slice", unsafe, got)
		}
	}

	// Matches exact, trailing slash, direct child, and deep backslash child; never matches siblings.
	got, err := database.FindMediaItemsUnderTargetDir(ctx, "/115/国产/91Tims")
	if err != nil {
		t.Fatalf("FindMediaItemsUnderTargetDir: %v", err)
	}
	keys := make([]string, 0, len(got))
	for _, it := range got {
		keys = append(keys, it.ItemKey)
	}
	wantKeys := []string{"k-exact", "k-trailing", "k-child", "k-backslash-deep"}
	if !slices.Equal(keys, wantKeys) {
		t.Fatalf("FindMediaItemsUnderTargetDir keys = %v, want %v", keys, wantKeys)
	}

	// Case-insensitive + trailing slash input matches the same subtree.
	gotUpper, err := database.FindMediaItemsUnderTargetDir(ctx, "/115/国产/91TIMS/")
	if err != nil {
		t.Fatalf("FindMediaItemsUnderTargetDir(upper): %v", err)
	}
	if len(gotUpper) != len(wantKeys) {
		t.Fatalf("FindMediaItemsUnderTargetDir(upper) len = %d, want %d", len(gotUpper), len(wantKeys))
	}

	// LIKE wildcard characters (% and _) are escaped properly.
	gotWild, err := database.FindMediaItemsUnderTargetDir(ctx, "/115/国产/100%_test")
	if err != nil {
		t.Fatalf("FindMediaItemsUnderTargetDir(wildcard): %v", err)
	}
	if len(gotWild) != 1 || gotWild[0].ItemKey != "k-wildcard-real" {
		t.Fatalf("FindMediaItemsUnderTargetDir(wildcard) = %+v, want only k-wildcard-real", gotWild)
	}
}

func TestFindHistoryUnderTargetDir(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t)

	entries := []*HistoryItem{
		{
			DryRun:       true,
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "dry.mp4",
			TargetDir:    "/115/国产/91Tims/288VIP",
		},
		{
			DryRun:       false,
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "exact.mp4",
			TargetDir:    "/115/国产/91Tims",
		},
		{
			DryRun:       false,
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "trailing.mp4",
			TargetDir:    "/115/国产/91Tims/",
		},
		{
			DryRun:       false,
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "child.mp4",
			TargetDir:    "/115/国产/91Tims/288VIP",
		},
		{
			DryRun:       false,
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "backslash.mp4",
			TargetDir:    `\115\国产\91Tims\288VIP\sub`,
		},
		{
			DryRun:       false,
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "sibling2.mp4",
			TargetDir:    "/115/国产/91Tims2",
		},
		{
			DryRun:       false,
			MediaType:    "cn",
			Action:       "ingested",
			OriginalName: "sibling-cn.mp4",
			TargetDir:    "/115/国产/91Tims原版福利",
		},
	}
	for _, h := range entries {
		if err := database.InsertHistory(ctx, h); err != nil {
			t.Fatalf("InsertHistory %q: %v", h.OriginalName, err)
		}
	}

	// Empty or root paths must return an empty non-nil slice.
	for _, unsafe := range []string{"", "   ", "/", "///", `\`, "."} {
		got, err := database.FindHistoryUnderTargetDir(ctx, unsafe)
		if err != nil {
			t.Fatalf("FindHistoryUnderTargetDir(%q) err = %v", unsafe, err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("FindHistoryUnderTargetDir(%q) = %#v, want empty non-nil slice", unsafe, got)
		}
	}

	// Non-dry-run subtree matches ordered by id DESC; siblings excluded.
	got, err := database.FindHistoryUnderTargetDir(ctx, "/115/国产/91Tims")
	if err != nil {
		t.Fatalf("FindHistoryUnderTargetDir: %v", err)
	}
	names := make([]string, 0, len(got))
	for _, h := range got {
		names = append(names, h.OriginalName)
	}
	wantNames := []string{"backslash.mp4", "child.mp4", "trailing.mp4", "exact.mp4"}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("FindHistoryUnderTargetDir names = %v, want %v", names, wantNames)
	}
}
