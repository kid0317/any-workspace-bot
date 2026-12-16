package storage

import (
	"context"
	"fmt"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestStandaloneScopeBeforeDDL(t *testing.T) {
	for _, kind := range []string{"empty", "ours", "mixed", "legacy", "unrelated", "empty_marker", "wrong_checksum"} {
		t.Run(kind, func(t *testing.T) {
			s, m := mockStore(t)
			s.database.Name = "fresh_install"
			s.database.AdoptionManifest = ""
			m.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"name"}).AddRow("fresh_install"))
			tables := sqlmock.NewRows([]string{"table_name"})
			switch kind {
			case "ours", "mixed", "empty_marker", "wrong_checksum":
				tables.AddRow("anybot_schema_migrations").AddRow("apps")
				if kind == "mixed" {
					tables.AddRow("customers")
				}
			case "legacy":
				tables.AddRow("schema_migrations").AddRow("apps")
			case "unrelated":
				tables.AddRow("customers")
			}
			m.ExpectQuery("SELECT table_name FROM information_schema.tables").WillReturnRows(tables)
			if kind == "ours" || kind == "mixed" || kind == "empty_marker" || kind == "wrong_checksum" {
				rows := sqlmock.NewRows([]string{"version", "checksum"})
				if kind != "empty_marker" {
					v := migrationFiles()[0]
					sum := v.Checksum
					if kind == "wrong_checksum" {
						sum = fmt.Sprintf("%064d", 0)
					}
					rows.AddRow(v.Name, sum)
				}
				m.ExpectQuery("SELECT version,checksum FROM anybot_schema_migrations").WillReturnRows(rows)
			}
			err := s.checkScope(context.Background())
			wantOK := kind == "empty" || kind == "ours"
			if (err == nil) != wantOK {
				t.Fatalf("scope %s: %v", kind, err)
			}
			if err = m.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
