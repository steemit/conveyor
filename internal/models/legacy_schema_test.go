package models_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/steemit/conveyor/internal/models"
	"github.com/steemit/conveyor/internal/modelstest"
)

// Booting against a database created by the TypeScript version must not run
// any DDL: the legacy tables are used exactly as they are (#67).
func TestLegacyPostgres_BootLeavesSchemaUntouched(t *testing.T) {
	db, before := modelstest.LegacyPostgres(t)
	if after := modelstest.Fingerprint(t, db); after != before {
		t.Fatalf("booting changed the legacy schema\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}

	// Writes through the models must not either.
	carol := models.User{Account: "carol"}
	if err := db.Create(&carol).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.UserTag{UID: "carol", Tag: "accepted_tos", Memo: "m"}).Error; err != nil {
		t.Fatal(err)
	}

	// A second boot (rolling restart) is equally silent.
	again := modelstest.Reopen(t)
	if after := modelstest.Fingerprint(t, again); after != before {
		t.Fatalf("rebooting changed the legacy schema\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
}

// TestLegacyPostgres_ModelsAgainstLegacySchema drives the models against the
// legacy tables: legacy rows are visible again, new rows satisfy the legacy
// NOT NULL timestamps, and the legacy unique constraint and SERIAL column
// still do their job.
func TestLegacyPostgres_ModelsAgainstLegacySchema(t *testing.T) {
	db, _ := modelstest.LegacyPostgres(t)

	var alice models.User
	if err := db.First(&alice, "account = ?", "legacy-alice").Error; err != nil {
		t.Fatalf("legacy row not visible through the models: %v", err)
	}
	if alice.Email == nil || *alice.Email != "legacy-alice@example.com" ||
		alice.Phone == nil || *alice.Phone != "+15550000001" {
		t.Fatalf("unexpected legacy row: %+v", alice)
	}
	if alice.CreatedAt.Year() != 2018 || alice.UpdatedAt.Year() != 2018 {
		t.Fatalf("legacy timestamps not mapped: createdAt %v, updatedAt %v", alice.CreatedAt, alice.UpdatedAt)
	}

	email := "carol@example.com"
	carol := models.User{Account: "carol", Email: &email}
	if err := db.Create(&carol).Error; err != nil {
		t.Fatalf("insert into legacy users: %v", err)
	}
	if carol.CreatedAt.IsZero() || carol.UpdatedAt.IsZero() {
		t.Fatalf("Create should fill the legacy NOT NULL timestamps: %+v", carol)
	}

	// users_email_key still enforces uniqueness.
	if err := db.Create(&models.User{Account: "dave", Email: &email}).Error; err == nil {
		t.Fatal("expected the legacy unique constraint on users.email to reject a duplicate")
	}

	// usertags.id is the legacy SERIAL; the camelCase soft-delete column works.
	ut := models.UserTag{UID: "carol", Tag: "accepted_tos", Memo: "m"}
	if err := db.Create(&ut).Error; err != nil {
		t.Fatalf("insert into legacy usertags: %v", err)
	}
	if ut.ID != 3 { // two seeded rows
		t.Fatalf("expected the legacy sequence to assign id 3, got %d", ut.ID)
	}
	now := time.Now()
	if err := db.Model(&models.UserTag{}).
		Where("uid = ? AND tag = ?", "carol", "accepted_tos").Update("deletedAt", now).Error; err != nil {
		t.Fatal(err)
	}
	var active int64
	db.Model(&models.UserTag{}).Where("uid = ? AND "+models.ColDeletedAt+" IS NULL", "carol").Count(&active)
	if active != 0 {
		t.Fatalf("expected 0 active rows after soft delete, got %d", active)
	}
	var all []models.UserTag
	db.Where("uid = ?", "legacy-alice").Order(models.ColCreatedAt + " ASC").Find(&all)
	if len(all) != 2 || all[0].Tag != "accepted_tos_20180614" ||
		all[1].Tag != "accepted_tos" || all[1].DeletedAt == nil {
		t.Fatalf("unexpected legacy usertags: %+v", all)
	}

	// tags: legacy rows plus a new one with filled-in timestamps.
	tag := models.Tag{Name: "new_tag", Description: "d"}
	if err := db.Create(&tag).Error; err != nil {
		t.Fatalf("insert into legacy tags: %v", err)
	}
	var count int64
	db.Model(&models.Tag{}).Count(&count)
	if count != 3 || tag.CreatedAt.IsZero() || tag.UpdatedAt.IsZero() {
		t.Fatalf("expected 3 tags and filled timestamps, got count %d, tag %+v", count, tag)
	}
}

// singularSchema is what a Go build with the table-name bug (#67) creates:
// singular tables with GORM's snake_case columns.
const singularSchema = `
CREATE TABLE "user" ("account" text PRIMARY KEY, "email" text UNIQUE, "phone" text UNIQUE);
INSERT INTO "user" ("account", "email") VALUES ('carol', 'carol@example.com'), ('dave', 'dave@example.com');
CREATE TABLE "tag" ("name" text PRIMARY KEY, "description" text NOT NULL);
INSERT INTO "tag" VALUES ('accepted_tos', 'Accepted TOS'), ('accepted_tos_20180614', 'Accepted TOS 2018-06-14');
CREATE TABLE "usertag" ("id" SERIAL PRIMARY KEY, "uid" text NOT NULL, "tag" text NOT NULL, "memo" text NOT NULL,
  "deleted_at" timestamptz, "created_at" timestamptz NOT NULL);
INSERT INTO "usertag" ("uid", "tag", "memo", "created_at")
  VALUES ('carol', 'accepted_tos', 'm', now()), ('carol', 'accepted_tos_20180614', 'm', now())`

// mixedDatabase starts from the legacy schema, swaps the three legacy tables
// for the singular ones a Go build with the table-name bug (#67) creates, and
// boots the fixed version next to them. It returns the column layout the
// legacy tables had before the swap.
func mixedDatabase(t *testing.T) (*gorm.DB, []columnRow) {
	t.Helper()
	db, _ := modelstest.LegacyPostgres(t)
	legacy := columnLayout(t, db)
	for _, stmt := range []string{`DROP TABLE "usertags", "tags", "users" CASCADE`, singularSchema} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}

	fixed := modelstest.Reopen(t)
	tables := func(names string) (count int64) {
		fixed.Raw(`SELECT count(*) FROM information_schema.tables
		             WHERE table_schema = 'public' AND table_name IN (` + names + `)`).Scan(&count)
		return count
	}
	if singular, legacyTables := tables(`'user','tag','usertag'`), tables(`'users','tags','usertags'`); singular != 3 || legacyTables != 3 {
		t.Fatalf("expected both sets of tables, got %d singular and %d legacy", singular, legacyTables)
	}
	return fixed, legacy
}

// runReadmeMigration runs the migration documented in README.md twice: it is
// documented as idempotent.
func runReadmeMigration(t *testing.T, db *gorm.DB) {
	t.Helper()
	migration := readmeMigration(t)
	for run := 1; run <= 2; run++ {
		if err := db.Exec(migration).Error; err != nil {
			t.Fatalf("README migration, run %d: %v", run, err)
		}
	}
}

// TestLegacyPostgres_UpgradeFromSingularTables covers a database created by a
// Go build that still had the singular tables: booting the fixed version
// leaves them untouched and creates the legacy-shaped tables next to them,
// and the migration documented in README.md moves the rows across.
func TestLegacyPostgres_UpgradeFromSingularTables(t *testing.T) {
	fixed, legacy := mixedDatabase(t)

	// The tables the Go version creates have the legacy column layout, so a
	// fresh deployment behaves like one created by the TypeScript version.
	// (Constraints differ by design: unique indexes instead of UNIQUE
	// constraints, and no foreign key.)
	if fresh := columnLayout(t, fixed); !reflect.DeepEqual(fresh, legacy) {
		t.Fatalf("Go-created tables should have the legacy column layout:\n legacy: %v\n fresh:  %v", legacy, fresh)
	}

	runReadmeMigration(t, fixed)
	count := func(table string) (n int64) {
		fixed.Table(table).Count(&n)
		return n
	}
	if users, tags, usertags := count("users"), count("tags"), count("usertags"); users != 2 || tags != 2 || usertags != 2 {
		t.Fatalf("after the migration expected 2 users, 2 tags and 2 usertags, got %d, %d, %d", users, tags, usertags)
	}
	var carol models.User
	if err := fixed.First(&carol, "account = ?", "carol").Error; err != nil {
		t.Fatalf("migrated row not readable through the models: %v", err)
	}
}

// TestLegacyPostgres_MigrationMarksCollidingAddress: a legacy row keeps its
// address, and an account from "user" that collides with it is merged with the
// marker appended instead of being dropped. A colliding phone number is
// stored as NULL.
func TestLegacyPostgres_MigrationMarksCollidingAddress(t *testing.T) {
	fixed, _ := mixedDatabase(t)
	for _, stmt := range []string{
		// erin owns carol's address, frank owns dave's phone number.
		`INSERT INTO "users" ("account", "email", "createdAt", "updatedAt") VALUES ('erin', 'carol@example.com', now(), now())`,
		`INSERT INTO "users" ("account", "phone", "createdAt", "updatedAt") VALUES ('frank', '+15550001111', now(), now())`,
		`UPDATE "user" SET "phone" = '+15550001111' WHERE "account" = 'dave'`,
	} {
		if err := fixed.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}

	runReadmeMigration(t, fixed)

	var users int64
	fixed.Table("users").Count(&users)
	if users != 4 {
		t.Fatalf("expected the 2 legacy and the 2 migrated accounts in users, got %d rows", users)
	}
	email := func(account string) string {
		t.Helper()
		var row models.User
		if err := fixed.First(&row, "account = ?", account).Error; err != nil {
			t.Fatal(err)
		}
		if row.Email == nil {
			return ""
		}
		return *row.Email
	}
	if got := email("carol"); got != "carol@example.com__issue67" {
		t.Fatalf("colliding address should carry the marker, got %q", got)
	}
	if got := email("erin"); got != "carol@example.com" {
		t.Fatalf("the legacy owner must keep its address, got %q", got)
	}
	if got := email("dave"); got != "dave@example.com" {
		t.Fatalf("a non-colliding address must be kept as is, got %q", got)
	}

	var dave, frank models.User
	if err := fixed.First(&dave, "account = ?", "dave").Error; err != nil {
		t.Fatal(err)
	}
	if dave.Phone != nil {
		t.Fatalf("a colliding phone number should be stored as NULL, got %q", *dave.Phone)
	}
	if err := fixed.First(&frank, "account = ?", "frank").Error; err != nil {
		t.Fatal(err)
	}
	if frank.Phone == nil || *frank.Phone != "+15550001111" {
		t.Fatalf("the legacy owner must keep its phone number, got %v", frank.Phone)
	}
}

// TestLegacyPostgres_MigrationRefusesAmbiguousMarker: when the marked address
// is already taken, the documented migration fails before writing anything,
// so no account is silently skipped.
func TestLegacyPostgres_MigrationRefusesAmbiguousMarker(t *testing.T) {
	fixed, _ := mixedDatabase(t)
	for _, stmt := range []string{
		`INSERT INTO "users" ("account", "email", "createdAt", "updatedAt") VALUES ('erin', 'carol@example.com', now(), now())`,
		`INSERT INTO "users" ("account", "email", "createdAt", "updatedAt") VALUES ('frank', 'carol@example.com__issue67', now(), now())`,
	} {
		if err := fixed.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}

	err := fixed.Exec(readmeMigration(t)).Error
	if err == nil || !strings.Contains(err.Error(), "__issue67") {
		t.Fatalf("expected the migration to refuse the ambiguous marker, got %v", err)
	}
	// dave would have merged on his own; the whole run is rejected.
	var users int64
	fixed.Table("users").Count(&users)
	if users != 2 {
		t.Fatalf("a refused migration must not write anything, users has %d rows", users)
	}
}

// readmeMigration extracts the first SQL block of README.md, so the documented
// migration is what the test runs.
func readmeMigration(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(string(raw), "```sql\n")
	if !ok {
		t.Fatal("README.md has no SQL block")
	}
	block, _, _ = strings.Cut(block, "```")
	return block
}

// columnRow is one row of information_schema.columns.
type columnRow struct {
	TableName  string
	ColumnName string
	UdtName    string
	IsNullable string
}

// columnLayout lists table, column, type and nullability of the legacy tables.
func columnLayout(t *testing.T, db *gorm.DB) []columnRow {
	t.Helper()
	var rows []columnRow
	if err := db.Raw(`SELECT table_name, column_name, udt_name, is_nullable
	                    FROM information_schema.columns
	                   WHERE table_schema = 'public' AND table_name IN ('users', 'tags', 'usertags')
	                   ORDER BY table_name, ordinal_position`).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}
