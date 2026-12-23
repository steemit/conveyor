// Package models defines the GORM models for conveyor's relational database
// (users, tags, user-tag assignments).
//
// The Go version shares its database with the original TypeScript/Sequelize
// implementation (src/database.ts on the legacy branch), so the models mirror
// that schema exactly: table names, column names, column types and index
// names. The legacy schema is the contract — the Go version only creates
// tables that are missing and never alters existing ones (see NewDB).
package models

import (
	"fmt"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/steemit/conveyor/internal/config"
)

// Legacy column names created by Sequelize. They are camelCase, so raw SQL
// fragments (Where / Order / Update with a string) must double-quote them:
// PostgreSQL folds unquoted identifiers to lower case. The plain lower-case
// columns (account, email, phone, name, description, uid, tag, memo) need no
// quoting.
const (
	ColDeletedAt = `"deletedAt"`
	ColCreatedAt = `"createdAt"`
	ColUpdatedAt = `"updatedAt"`
)

// User stores sensitive user data (email, phone). Conveyor is the central
// store for this data — no other service should persist it.
//
// Table "users": Sequelize model "user" (database.ts:30). Sequelize
// pluralises model names unless tableName or freezeTableName is set, and the
// legacy model sets neither.
type User struct {
	Account string  `gorm:"column:account;type:varchar(255);primaryKey" json:"account"`
	Email   *string `gorm:"column:email;type:varchar(255);uniqueIndex:users_email_key" json:"email,omitempty"`
	Phone   *string `gorm:"column:phone;type:varchar(255);uniqueIndex:users_phone_key" json:"phone,omitempty"`
	// Legacy columns are NOT NULL without a server default: GORM fills both
	// in on every Create and Updates.
	CreatedAt time.Time `gorm:"column:createdAt;not null" json:"-"`
	UpdatedAt time.Time `gorm:"column:updatedAt;not null" json:"-"`
}

// TableName returns the legacy table name.
func (User) TableName() string { return "users" }

// Tag is a user-defined classification label.
//
// Table "tags": Sequelize model "tag" (database.ts:65).
type Tag struct {
	Name        string    `gorm:"column:name;type:varchar(255);primaryKey" json:"name"`
	Description string    `gorm:"column:description;type:varchar(255);not null" json:"description"`
	CreatedAt   time.Time `gorm:"column:createdAt;not null" json:"-"`
	UpdatedAt   time.Time `gorm:"column:updatedAt;not null" json:"-"`
}

// TableName returns the legacy table name.
func (Tag) TableName() string { return "tags" }

// UserTag associates a uid (account or other identifier) with a tag.
//
// Table "usertags": Sequelize model "usertag" (database.ts:95).
//
// DESIGN DECISION — no DB-level foreign key constraint on Tag:
//
// The legacy database has a FK usertags.tag → tags.name, created by
// Sequelize. The Go version does NOT create this FK when it creates the
// tables (GORM's philosophy is that relations are managed at the application
// layer). This means:
//   - The legacy FK remains in place (the Go version never alters existing
//     tables), so inserting a usertag with a non-existent tag still triggers
//     a DB FK error there.
//   - On a database created by the Go version the FK does not exist, so the
//     "tag not found" check MUST be performed at the application layer
//     (assign_tag handler queries Tag first before inserting UserTag).
//
// DESIGN DECISION — DeletedAt is *time.Time, NOT gorm.DeletedAt:
//
// The TS code uses deletedAt as a plain nullable column (not Sequelize's
// built-in paranoid mode). getTagsForUser(audit=true) queries ALL records
// including soft-deleted ones. GORM's gorm.DeletedAt auto-filters soft-deleted
// rows from every query, which would break the audit query. Using *time.Time
// gives us full manual control over the soft-delete behaviour.
type UserTag struct {
	// Legacy column is SERIAL (integer): the zero value is left out of the
	// INSERT and the database sequence assigns the id.
	ID        int        `gorm:"column:id;primaryKey;autoIncrement;size:32" json:"id"`
	UID       string     `gorm:"column:uid;type:varchar(255);not null;index:usertags_uid" json:"uid"`
	Tag       string     `gorm:"column:tag;type:varchar(255);not null" json:"tag"` // no FK — see above
	DeletedAt *time.Time `gorm:"column:deletedAt" json:"deletedAt,omitempty"`      // manual soft-delete
	Memo      string     `gorm:"column:memo;type:varchar(255);not null" json:"memo"`
	CreatedAt time.Time  `gorm:"column:createdAt;not null" json:"createdAt"` // audit sort uses this
	UpdatedAt time.Time  `gorm:"column:updatedAt;not null" json:"-"`         // GORM auto; legacy NOT NULL
}

// TableName returns the legacy table name.
func (UserTag) TableName() string { return "usertags" }

// NewDB opens a GORM connection and makes sure the three tables exist, based
// on the configured dialect (sqlite for dev, postgres for production).
func NewDB(cfg config.DatabaseConfig) (*gorm.DB, error) {
	var db *gorm.DB
	var err error

	switch cfg.Dialect {
	case "sqlite":
		dsn := "file:conveyor.db?cache=shared"
		db, err = gorm.Open(sqlite.Open(dsn), &gorm.Config{
			Logger: logger.Default.LogMode(logger.Warn),
		})
	case "postgres":
		db, err = gorm.Open(postgres.Open(postgresDSN(cfg)), &gorm.Config{
			Logger: logger.Default.LogMode(logger.Warn),
		})
	default:
		return nil, fmt.Errorf("unsupported database dialect: %s", cfg.Dialect)
	}
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	if err := createTablesIfMissing(db); err != nil {
		return nil, err
	}

	return db, nil
}

// createTablesIfMissing creates every model table that does not exist yet and
// leaves existing tables untouched.
//
// DESIGN DECISION — create-if-missing instead of gorm.AutoMigrate:
//
// On a database created by the TypeScript version the tables already exist
// with Sequelize's DDL, and AutoMigrate does not converge on that schema
// (verified against gorm.io/gorm v1.31.2 and driver/postgres v1.6.0 on the
// legacy DDL):
//
//   - unless every string column is pinned to VARCHAR(255) it rewrites them
//     to TEXT with ALTER TABLE ... ALTER COLUMN, which takes an ACCESS
//     EXCLUSIVE lock;
//   - MigrateColumnUnique derives the constraint name uni_<table>_<column>,
//     so it runs ALTER TABLE "users" DROP CONSTRAINT "uni_users_email" — a
//     constraint that does not exist — and returns an error.
//
// Each statement commits on its own, so the failed boot leaves the table
// half-migrated and the container restarts into the same failure. A service
// must not mutate its schema on boot: the Go version only creates missing
// tables, and schema changes ship as explicit, reviewed migrations instead.
func createTablesIfMissing(db *gorm.DB) error {
	for _, model := range []interface{}{&User{}, &Tag{}, &UserTag{}} {
		if db.Migrator().HasTable(model) {
			continue
		}
		if err := db.Migrator().CreateTable(model); err != nil {
			// Another instance may have created the table concurrently
			// (two instances booting at once): that is success.
			if db.Migrator().HasTable(model) {
				continue
			}
			return fmt.Errorf("create table %s: %w", model.(tabler).TableName(), err)
		}
	}
	return nil
}

type tabler interface{ TableName() string }

// postgresDSN builds the libpq connection string from the database config.
// The TLS posture is deployment-controlled (audit 2026-08-18 T-008): sslmode
// defaults to "prefer" so self-hosted deployments work out of the box, while
// PII-carrying deployments set sslmode=verify-full plus sslrootcert (e.g. the
// vendored RDS bundle) via DATABASE_SSL_MODE / DATABASE_SSL_ROOT_CERT.
func postgresDSN(cfg config.DatabaseConfig) string {
	sslMode := cfg.SSLMode
	if sslMode == "" {
		sslMode = "prefer"
	}
	dsn := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		cfg.Host, cfg.Port, cfg.Username, cfg.Password, cfg.Name, sslMode,
	)
	if cfg.SSLRootCert != "" {
		dsn += fmt.Sprintf(" sslrootcert='%s'", cfg.SSLRootCert)
	}
	return dsn
}

// NewTestDB creates an in-memory SQLite database (for unit tests). Each call
// returns an independent database — tests never share state.
func NewTestDB() (*gorm.DB, error) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, err
	}
	if err := createTablesIfMissing(db); err != nil {
		return nil, err
	}
	return db, nil
}
