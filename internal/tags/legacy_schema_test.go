package tags

import (
	"testing"

	"github.com/steemit/conveyor/internal/jsonrpc"
	"github.com/steemit/conveyor/internal/models"
	"github.com/steemit/conveyor/internal/modelstest"
)

func legacyTags(t *testing.T) *Tags {
	db, _ := modelstest.LegacyPostgres(t)
	return New(db, "admin")
}

func call(params string) *jsonrpc.Request { return &jsonrpc.Request{Params: []byte(params)} }

// TestLegacyPostgres_TagsAgainstLegacySchema runs the tag handlers against a
// database created by the TypeScript version (#67): existing tags are found,
// the camelCase soft-delete column is read and written, and the legacy
// foreign key still guards usertags.tag.
func TestLegacyPostgres_TagsAgainstLegacySchema(t *testing.T) {
	tg := legacyTags(t)
	ctx := adminCtx()

	// Existing tag definitions are listed.
	result, err := tg.listTags(ctx, &jsonrpc.Request{})
	if err != nil {
		t.Fatal(err)
	}
	if tags := result.([]map[string]string); len(tags) != 2 ||
		tags[0]["name"] != "accepted_tos" || tags[1]["name"] != "accepted_tos_20180614" {
		t.Fatalf("expected the legacy tag definitions, got %v", tags)
	}

	// The tag faucet assigns exists on a legacy database, and assigning it
	// again is idempotent.
	if _, err := tg.assignTag(ctx, call(`{"uid":"carol","tag":"accepted_tos_20180614"}`)); err != nil {
		t.Fatalf("assign_tag against the legacy tables: %v", err)
	}
	again, err := tg.assignTag(ctx, call(`{"uid":"carol","tag":"accepted_tos_20180614"}`))
	if err != nil || len(again.([]string)) != 0 {
		t.Fatalf("expected a silent no-op on re-assign, got %v, %v", again, err)
	}

	// An unknown tag is still rejected before touching the database.
	if _, err := tg.assignTag(ctx, call(`{"uid":"carol","tag":"ghost"}`)); errCode(err) != 420 {
		t.Fatalf("expected 420 for an unknown tag, got %v", err)
	}

	// Legacy assignment history is readable, ordered by "createdAt".
	result, err = tg.getTagsForUser(ctx, call(`{"uid":"legacy-alice","audit":true}`))
	if err != nil {
		t.Fatal(err)
	}
	audit := result.([]map[string]any)
	if len(audit) != 2 || audit[0]["tag"] != "accepted_tos_20180614" ||
		audit[1]["tag"] != "accepted_tos" || audit[1]["deletedAt"] == nil {
		t.Fatalf("unexpected legacy audit history: %v", audit)
	}

	// The active view hides the legacy soft-deleted row.
	result, _ = tg.getTagsForUser(ctx, call(`{"uid":"legacy-alice","audit":false}`))
	if tags := result.([]string); len(tags) != 1 || tags[0] != "accepted_tos_20180614" {
		t.Fatalf("expected only the active legacy tag, got %v", tags)
	}

	// unassign_tag writes "deletedAt" on the row created above.
	if _, err := tg.unassignTag(ctx, call(`{"uid":"carol","tag":"accepted_tos_20180614"}`)); err != nil {
		t.Fatal(err)
	}
	result, _ = tg.getTagsForUser(ctx, call(`{"uid":"carol","audit":false}`))
	if tags := result.([]string); len(tags) != 0 {
		t.Fatalf("expected no active tags after unassign, got %v", tags)
	}
	var row models.UserTag
	if err := tg.db.First(&row, "uid = ?", "carol").Error; err != nil {
		t.Fatal(err)
	}
	if row.DeletedAt == nil || row.UpdatedAt.Before(row.CreatedAt) {
		t.Fatalf("unassign should set deletedAt and bump updatedAt: %+v", row)
	}

	// get_users_by_tags ignores soft-deleted rows.
	result, err = tg.getUsersByTags(ctx, call(`{"tags":["accepted_tos_20180614"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if users := result.([]string); len(users) != 1 || users[0] != "legacy-alice" {
		t.Fatalf("expected only legacy-alice, got %v", users)
	}
	result, _ = tg.getUsersByTags(ctx, call(`{"tags":["accepted_tos"]}`))
	if users := result.([]string); len(users) != 0 {
		t.Fatalf("the only accepted_tos row is soft-deleted, got %v", users)
	}

	// define_tag inserts with the legacy NOT NULL timestamps.
	if _, err := tg.defineTag(ctx, call(`{"tag":"new_tag","description":"d"}`)); err != nil {
		t.Fatal(err)
	}
	result, _ = tg.listTags(ctx, &jsonrpc.Request{})
	if tags := result.([]map[string]string); len(tags) != 3 {
		t.Fatalf("expected 3 tags after define_tag, got %v", tags)
	}

	// The legacy foreign key usertags.tag -> tags.name is still in place.
	if err := tg.db.Create(&models.UserTag{UID: "x", Tag: "ghost", Memo: "m"}).Error; err == nil {
		t.Fatal("expected the legacy foreign key to reject an unknown tag")
	}
}

// errCode returns the JSON-RPC error code of err, or 0.
func errCode(err error) int {
	if e, ok := err.(*jsonrpc.Error); ok {
		return e.Code
	}
	return 0
}
