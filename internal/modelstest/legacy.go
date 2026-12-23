// Package modelstest provides a PostgreSQL database laid out with the legacy
// Sequelize schema, for tests that must prove the Go models and handlers work
// against a database created by the TypeScript version. It is the regression
// guard for the table-name mismatch (#67).
//
// The rehearsal is opt-in: every helper skips the calling test unless
// CONVEYOR_TEST_POSTGRES_DSN is set, for example:
//
//	docker run --rm -d -p 127.0.0.1:55432:5432 -e POSTGRES_USER=rehearsal \
//	  -e POSTGRES_PASSWORD=rehearsal -e POSTGRES_DB=conveyor_test postgres:15-alpine
//	CONVEYOR_TEST_POSTGRES_DSN='host=127.0.0.1 port=55432 user=rehearsal password=rehearsal dbname=conveyor_test sslmode=disable' \
//	  go test ./internal/...
//
// Every calling package gets its own database, named <dbname>_<package> and
// created on demand (the DSN's role needs CREATEDB), so packages that go test
// runs in parallel never wipe each other's schema. LegacyPostgres wipes that
// database on every call, so the name in the DSN has to end in _test.
package modelstest

import (
	"embed"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/steemit/conveyor/internal/config"
	"github.com/steemit/conveyor/internal/models"
)

// EnvDSN turns the legacy-schema rehearsal on (see package comment).
const EnvDSN = "CONVEYOR_TEST_POSTGRES_DSN"

//go:embed testdata/legacy_schema.sql testdata/legacy_seed.sql
var testdata embed.FS

// LegacyPostgres wipes the test database, lays out the legacy schema with a
// few synthetic rows, then opens it through models.NewDB exactly as the
// service does on boot. It returns that connection together with the schema
// fingerprint captured right before models.NewDB ran, so callers can assert
// that booting issued no DDL.
func LegacyPostgres(t testing.TB) (*gorm.DB, string) {
	t.Helper()
	base := Config(t)
	name := isolatedDatabase(t, base)

	admin := open(t, dsnFor(base, name))
	defer closeDB(t, admin)

	steps := []struct{ label, sql string }{
		{"drop schema", "DROP SCHEMA public CASCADE"},
		{"create schema", "CREATE SCHEMA public"},
		{"legacy schema", readTestdata(t, "testdata/legacy_schema.sql")},
		{"legacy seed", readTestdata(t, "testdata/legacy_seed.sql")},
	}
	for _, step := range steps {
		if err := admin.Exec(step.sql).Error; err != nil {
			t.Fatalf("rehearsal setup, %s: %v", step.label, err)
		}
	}
	before := Fingerprint(t, admin)

	cfg := base
	cfg.Name = name
	db, err := models.NewDB(cfg)
	if err != nil {
		t.Fatalf("models.NewDB: %v", err)
	}
	t.Cleanup(func() { closeDB(t, db) })
	return db, before
}

// Reopen boots the service code path again on the rehearsal database, the
// way a rolling restart does.
func Reopen(t testing.TB) *gorm.DB {
	t.Helper()
	cfg := Config(t)
	cfg.Name = isolatedDatabase(t, cfg)
	db, err := models.NewDB(cfg)
	if err != nil {
		t.Fatalf("models.NewDB (reopen): %v", err)
	}
	t.Cleanup(func() { closeDB(t, db) })
	return db
}

// Fingerprint returns a canonical description of everything in the public
// schema: relations, columns, constraints and indexes. Two equal fingerprints
// mean no DDL ran in between.
func Fingerprint(t testing.TB, db *gorm.DB) string {
	t.Helper()
	var lines []string
	if err := db.Raw(fingerprintSQL).Scan(&lines).Error; err != nil {
		t.Fatalf("schema fingerprint: %v", err)
	}
	return strings.Join(lines, "\n")
}

const fingerprintSQL = `
SELECT format('relation   %s %s', relname, relkind)
  FROM pg_class
 WHERE relnamespace = 'public'::regnamespace
UNION ALL
SELECT format('column     %s %s %s len=%s null=%s default=%s', table_name, column_name, udt_name,
              character_maximum_length, is_nullable, column_default)
  FROM information_schema.columns
 WHERE table_schema = 'public' AND table_name IN ('users', 'tags', 'usertags')
UNION ALL
SELECT format('constraint %s %s %s', conrelid::regclass, conname, pg_get_constraintdef(oid))
  FROM pg_constraint
 WHERE connamespace = 'public'::regnamespace
   AND contype <> 'n' -- PostgreSQL 18 lists NOT NULL as constraints
   AND conrelid::regclass::text IN ('users', 'tags', 'usertags')
UNION ALL
SELECT format('index      %s %s', indexname, indexdef)
  FROM pg_indexes
 WHERE schemaname = 'public' AND tablename IN ('users', 'tags', 'usertags')
ORDER BY 1`

// Config parses CONVEYOR_TEST_POSTGRES_DSN into the service's database
// config, so tests boot the real code path. It skips the test when the
// variable is unset.
func Config(t testing.TB) config.DatabaseConfig {
	t.Helper()
	raw := os.Getenv(EnvDSN)
	if raw == "" {
		t.Skipf("set %s to run the legacy-schema rehearsal (see package modelstest)", EnvDSN)
	}

	cfg := config.DatabaseConfig{Dialect: "postgres", SSLMode: "disable"}
	for _, kv := range strings.Fields(raw) {
		key, value, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("malformed %s entry %q", EnvDSN, kv)
		}
		switch key {
		case "host":
			cfg.Host = value
		case "port":
			cfg.Port = value
		case "user":
			cfg.Username = value
		case "password":
			cfg.Password = value
		case "dbname":
			cfg.Name = value
		case "sslmode":
			cfg.SSLMode = value
		}
	}
	if cfg.Name == "" {
		t.Fatalf("%s needs a dbname", EnvDSN)
	}
	return cfg
}

// isolatedDatabase returns the name of the calling package's own database,
// creating it if it does not exist yet. Callers must call it directly from the
// test: the package name is read from the call stack.
func isolatedDatabase(t testing.TB, base config.DatabaseConfig) string {
	t.Helper()

	pc, _, _, ok := runtime.Caller(2)
	if !ok {
		t.Fatal("cannot determine the calling package")
	}
	fn := runtime.FuncForPC(pc).Name()
	pkg := fn[strings.LastIndex(fn, "/")+1:]
	pkg = strings.SplitN(pkg, ".", 2)[0]
	name := base.Name
	if !strings.HasSuffix(name, "_test") {
		name += "_test"
	}
	name = sanitizeIdentifier(name + "_" + pkg)
	if len(name) > 63 {
		name = name[:63]
	}

	// The maintenance database always exists; the one named in the DSN
	// does not have to.
	root := open(t, dsnFor(base, "postgres"))
	defer closeDB(t, root)
	var exists int64
	root.Raw("SELECT count(*) FROM pg_database WHERE datname = ?", name).Scan(&exists)
	if exists == 0 {
		if err := root.Exec(fmt.Sprintf("CREATE DATABASE %s", quoteIdentifier(name))).Error; err != nil {
			t.Fatalf("create rehearsal database %s: %v", name, err)
		}
	}
	return name
}

func dsnFor(cfg config.DatabaseConfig, name string) string {
	return fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		cfg.Host, cfg.Port, cfg.Username, cfg.Password, name, cfg.SSLMode)
}

// sanitizeIdentifier keeps what is safe in an unquoted lower-case identifier.
func sanitizeIdentifier(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

func quoteIdentifier(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

func open(t testing.TB, dsn string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open %s: %v", EnvDSN, err)
	}
	return db
}

func closeDB(t testing.TB, db *gorm.DB) {
	t.Helper()
	sqlDB, err := db.DB()
	if err == nil {
		if err := sqlDB.Close(); err != nil {
			t.Errorf("close database: %v", err)
		}
	}
}

func readTestdata(t testing.TB, name string) string {
	t.Helper()
	raw, err := testdata.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(raw)
}
