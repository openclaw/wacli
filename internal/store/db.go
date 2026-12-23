package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/mattn/go-sqlite3"
	"github.com/openclaw/wacli/internal/fsutil"
	"github.com/openclaw/wacli/internal/sqliteutil"
	"github.com/openclaw/wacli/internal/store/storedb"
)

type DB struct {
	path       string
	sql        *sql.DB
	q          *storedb.Queries
	ftsEnabled bool
	// A store written by an older build has no receipt table, and a read-only
	// open cannot create one, so message queries ask for the counts only when
	// the table is there.
	receiptsEnabled bool
	readRows        queryRows
}

func Open(path string) (*DB, error) {
	return open(path, false)
}

// OpenIngestionWriter shares the initialized mirror, but bounds lock waits
// independently of the foreground command's connection. SQLite's normal
// five-second busy handler can outlive cancellation of a short command.
func (d *DB) OpenIngestionWriter() (*DB, error) {
	db, err := sql.Open("sqlite3", sqliteutil.FileURI(d.path, "mode=rw&_foreign_keys=on&_busy_timeout=50&_txlock=immediate&_synchronous=NORMAL"))
	if err != nil {
		return nil, err
	}
	return &DB{path: d.path, sql: db, q: storedb.New(db), ftsEnabled: d.ftsEnabled, receiptsEnabled: d.receiptsEnabled}, nil
}

func OpenReadOnly(path string) (*DB, error) {
	return open(path, true)
}

func open(path string, readOnly bool) (*DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("db path is required")
	}
	// Reject paths that could inject SQLite URI parameters (#59).
	if strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("db path must not contain '?' or '#'")
	}
	var uri string
	if readOnly {
		if _, err := os.Stat(path); err != nil {
			return nil, err
		}
		uri = sqliteutil.ReadOnlyURI(path, true)
	} else {
		if err := fsutil.EnsurePrivateDir(filepath.Dir(path)); err != nil {
			return nil, fmt.Errorf("create db directory: %w", err)
		}
		if err := sqliteutil.RestrictFiles(path); err != nil {
			return nil, err
		}
		uri = sqliteutil.FileURI(path, "_foreign_keys=on&_busy_timeout=5000")
	}
	db, err := sql.Open("sqlite3", uri)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	s := &DB{path: path, sql: db, q: storedb.New(db)}
	if readOnly {
		if err := s.validateReadable(); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("open read-only sqlite: %w", err)
		}
		// Until the first writable upgrade, search the original columns
		// directly so older indexes cannot hide matches in buttons.
		if s.detectMessagesFTS() {
			if err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master
				WHERE type='trigger' AND name='messages_au' AND instr(sql,'old.buttons')>0)`).Scan(&s.ftsEnabled); err != nil {
				_ = db.Close()
				return nil, err
			}
		}
		s.receiptsEnabled = s.hasTable("message_receipts")
		return s, nil
	}
	if err := s.init(); err != nil {
		_ = db.Close()
		return nil, err
	}
	s.receiptsEnabled = s.hasTable("message_receipts")
	if err := sqliteutil.RestrictFiles(path); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (d *DB) validateReadable() error {
	var n int
	return d.sql.QueryRow("SELECT count(*) FROM sqlite_master").Scan(&n)
}

func (d *DB) hasTable(name string) bool {
	ok, err := d.tableExists(name)
	return err == nil && ok
}

func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}
	return d.sql.Close()
}

func (d *DB) init() error {
	// Pragmas: keep consistent for writers/readers.
	_, _ = d.sql.Exec("PRAGMA journal_mode=WAL;")
	_, _ = d.sql.Exec("PRAGMA synchronous=NORMAL;")
	_, _ = d.sql.Exec("PRAGMA temp_store=MEMORY;")
	_, _ = d.sql.Exec("PRAGMA foreign_keys=ON;")

	if err := d.ensureSchema(); err != nil {
		return err
	}

	if err := d.cleanupChanges(); err != nil {
		return err
	}

	// Detect FTS5 availability independently of migration state. The migration
	// sets ftsEnabled only on first run; subsequent opens skip the migration.
	if !d.ftsEnabled {
		d.ftsEnabled = d.detectMessagesFTS()
	}

	return nil
}

func (d *DB) detectMessagesFTS() bool {
	ok, err := d.tableExists("messages_fts")
	if err != nil || !ok {
		return false
	}
	hasDisplayText, err := d.tableHasColumn("messages_fts", "display_text")
	if err != nil || !hasDisplayText {
		return false
	}
	// One row is enough: a build without FTS5 fails as soon as the table is
	// read. count(*) would walk the whole index on every open, a cost that
	// grows with the archive and that every command pays.
	var rowid int64
	err = d.sql.QueryRow("SELECT rowid FROM messages_fts LIMIT 1").Scan(&rowid)
	return err == nil || errors.Is(err, sql.ErrNoRows)
}
