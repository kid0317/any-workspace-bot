package adoption

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func identifier(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
func identifiers(names []string) string {
	out := make([]string, len(names))
	for i, s := range names {
		out[i] = identifier(s)
	}
	return strings.Join(out, ",")
}

func metadata(ctx context.Context, db *sql.DB, table string) (Table, error) {
	t := Table{Name: table}
	rows, err := db.QueryContext(ctx, `SELECT COLUMN_NAME,COLUMN_KEY FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? ORDER BY ORDINAL_POSITION`, table)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, key string
		if err = rows.Scan(&name, &key); err != nil {
			return t, err
		}
		t.Columns = append(t.Columns, name)
		if key == "PRI" {
			t.Keys = append(t.Keys, name)
		}
	}
	if rows.Err() != nil || len(t.Columns) == 0 || len(t.Keys) == 0 {
		return t, errors.New("migration_table_primary_key_required")
	}
	return t, nil
}

func values(rows *sql.Rows, n int) ([]any, error) {
	v, p := make([]any, n), make([]any, n)
	for i := range p {
		p[i] = &v[i]
	}
	err := rows.Scan(p...)
	return v, err
}
func continuationRow(t Table, row []any) []any {
	if t.Name != "chat_groups" {
		return row
	}
	key := rowKey(t, row)
	allowed := false
	if len(key) == 1 {
		for _, id := range t.MutableChannels {
			if id == key[0] {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		return row
	}
	out := append([]any(nil), row...)
	for i, c := range t.Columns {
		if c == "last_message_at" || c == "updated_at" {
			out[i] = nil
		}
	}
	return out
}
func rowKey(t Table, row []any) []string {
	var key []string
	for _, k := range t.Keys {
		for i, c := range t.Columns {
			if c == k {
				if raw, ok := row[i].([]byte); ok {
					key = append(key, string(raw))
				} else {
					key = append(key, fmt.Sprint(row[i]))
				}
			}
		}
	}
	return key
}

func snapshot(ctx context.Context, db *sql.DB, t Table, dir string) (Table, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+identifiers(t.Columns)+" FROM "+identifier(t.Name)+" ORDER BY "+identifiers(t.Keys))
	if err != nil {
		return t, err
	}
	defer rows.Close()
	t.KeysFile = filepath.Join(dir, t.Name+"-keys.ndjson")
	f, err := os.OpenFile(t.KeysFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return t, err
	}
	defer f.Close()
	full, continuation := sha256.New(), sha256.New()
	for rows.Next() {
		row, err := values(rows, len(t.Columns))
		if err != nil {
			return t, err
		}
		if err = json.NewEncoder(f).Encode(rowKey(t, row)); err != nil {
			return t, err
		}
		if err = json.NewEncoder(full).Encode(row); err != nil {
			return t, err
		}
		if err = json.NewEncoder(continuation).Encode(continuationRow(t, row)); err != nil {
			return t, err
		}
		t.Rows++
	}
	if rows.Err() != nil {
		return t, rows.Err()
	}
	t.Digest = hex.EncodeToString(full.Sum(nil))
	t.ContinuationDigest = hex.EncodeToString(continuation.Sum(nil))
	return t, nil
}

func VerifyTables(ctx context.Context, db *sql.DB, m Manifest, continued bool) error {
	for _, t := range m.Tables {
		f, err := os.Open(t.KeysFile)
		if err != nil {
			return errors.New("migration_baseline_keys_unavailable")
		}
		d := json.NewDecoder(f)
		hash := sha256.New()
		var count int64
		for {
			var key []string
			if err = d.Decode(&key); err == io.EOF {
				break
			}
			if err != nil {
				f.Close()
				return errors.New("migration_baseline_keys_invalid")
			}
			where, args := make([]string, len(t.Keys)), make([]any, len(t.Keys))
			if len(key) != len(t.Keys) {
				f.Close()
				return errors.New("migration_baseline_keys_invalid")
			}
			for i, k := range t.Keys {
				where[i] = identifier(k) + "=?"
				args[i] = key[i]
			}
			row := make([]any, len(t.Columns))
			ptr := make([]any, len(row))
			for i := range row {
				ptr[i] = &row[i]
			}
			if err = db.QueryRowContext(ctx, "SELECT "+identifiers(t.Columns)+" FROM "+identifier(t.Name)+" WHERE "+strings.Join(where, " AND "), args...).Scan(ptr...); err != nil {
				f.Close()
				return errors.New("migration_original_row_missing")
			}
			if continued {
				row = continuationRow(t, row)
			}
			if json.NewEncoder(hash).Encode(row) != nil {
				f.Close()
				return errors.New("migration_original_row_invalid")
			}
			count++
		}
		f.Close()
		want := t.Digest
		if continued {
			want = t.ContinuationDigest
		}
		if count != t.Rows || hex.EncodeToString(hash.Sum(nil)) != want {
			return fmt.Errorf("migration_original_content_changed:%s", t.Name)
		}
		var actual int64
		if err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+identifier(t.Name)).Scan(&actual); err != nil {
			return errors.New("migration_count_unavailable")
		}
		allowed := int64(0)
		if continued && t.Name == "messages" {
			if err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM awb_receipts WHERE migration_id=?`, m.MigrationID).Scan(&allowed); err != nil {
				return err
			}
		}
		if actual != t.Rows+allowed {
			return fmt.Errorf("migration_unaccounted_rows:%s", t.Name)
		}
	}
	return nil
}
