package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kid0317/any-workspace-bot/internal/config"
)

// sqlmock 1.5.2 does not assert TxOptions. This connector observes the actual
// options database/sql passes to the driver while retaining SQL expectations.
type optionConnector struct {
	source   driver.Driver
	dsn      string
	observed *driver.TxOptions
}

func (c optionConnector) Driver() driver.Driver { return c.source }
func (c optionConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.source.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &optionConn{Conn: conn, observed: c.observed}, nil
}

type optionConn struct {
	driver.Conn
	observed *driver.TxOptions
}

func (c *optionConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	*c.observed = opts
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}
func (c *optionConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func TestLegacyTransactionIsReadOnlyAtDriverBoundary(t *testing.T) {
	const dsn = "anybot-readonly-options-fixture"
	raw, m, err := sqlmock.NewWithDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var observed driver.TxOptions
	source := sql.OpenDB(optionConnector{source: raw.Driver(), dsn: dsn, observed: &observed})
	defer source.Close()
	a := sample(t)
	m.ExpectBegin()
	m.ExpectQuery("SELECT id, name").WithArgs(a.Name).WillReturnRows(appRow(a))
	m.ExpectRollback()
	if _, err := readLegacyApp(context.Background(), source, a.Name); err != nil {
		t.Fatal(err)
	}
	if !observed.ReadOnly || observed.Isolation != 0 {
		t.Fatal("legacy source must be read-only with the database default isolation")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestTargetImportUsesDatabaseDefaultIsolation(t *testing.T) {
	const dsn = "anybot-default-import-options-fixture"
	raw, m, err := sqlmock.NewWithDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var observed driver.TxOptions
	db := sql.OpenDB(optionConnector{source: raw.Driver(), dsn: dsn, observed: &observed})
	defer db.Close()
	s := &Store{DB: db, database: config.Database{Name: config.DevelopmentDatabase, AdoptionManifest: "fixture-adoption"}}
	a := sample(t)
	m.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow(config.DevelopmentDatabase))
	m.ExpectBegin()
	m.ExpectQuery(regexp.QuoteMeta("SELECT "+appColumns+" FROM apps WHERE id = ? OR name = ? OR feishu_app_id = ?")+"$").WithArgs(a.ID, a.Name, a.FeishuAppID).WillReturnRows(appRow(a))
	m.ExpectCommit()
	if _, err := s.ImportApp(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if observed.ReadOnly || observed.Isolation != 0 {
		t.Fatal("target import must use database default transaction options")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestExplicitTestIdentityPreservesChildBehaviorAndEnabled(t *testing.T) {
	source, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	a := sample(t)
	override := &IdentityOverride{ID: "test-id", Name: "observer-test", FeishuAppID: "cli_test", FeishuAppSecret: "test-secret"}
	m.ExpectBegin()
	m.ExpectQuery("SELECT id, name").WithArgs(a.Name).WillReturnRows(appRow(a))
	m.ExpectRollback()
	target, tm := mockStore(t)
	tm.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow(config.DevelopmentDatabase))
	tm.ExpectBegin()
	tm.ExpectQuery("SELECT id, name").WithArgs(override.ID, override.Name, override.FeishuAppID).WillReturnRows(sqlmock.NewRows(columns))
	tm.ExpectExec("INSERT INTO apps").WithArgs(override.ID, override.Name, override.FeishuAppID, override.FeishuAppSecret, a.WorkspaceDir, a.WorkspaceMode, a.Model, a.ReasoningEffort, a.GroupMessageTriggerMode, false).WillReturnResult(sqlmock.NewResult(0, 1))
	tm.ExpectCommit()
	result, err := target.importFromSource(context.Background(), source, a.Name, override)
	if err != nil {
		t.Fatal(err)
	}
	if result.App.ID != override.ID || result.App.Name != override.Name || result.App.FeishuAppID != override.FeishuAppID || result.App.FeishuAppSecret != override.FeishuAppSecret || result.App.Enabled || result.App.WorkspaceDir != a.WorkspaceDir || result.App.WorkspaceMode != a.WorkspaceMode || result.App.Model != a.Model || result.App.ReasoningEffort != a.ReasoningEffort || result.App.GroupMessageTriggerMode != a.GroupMessageTriggerMode {
		t.Fatal("override changed behavior or omitted identity")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if err := tm.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestLegacySourceMustHaveExactlyOneNamedApp(t *testing.T) {
	for _, count := range []int{0, 2} {
		source, m, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		a := sample(t)
		rows := sqlmock.NewRows(columns)
		for i := 0; i < count; i++ {
			rows.AddRow(a.ID, a.Name, a.FeishuAppID, a.FeishuAppSecret, a.WorkspaceDir, a.WorkspaceMode, a.Model, a.ReasoningEffort, a.GroupMessageTriggerMode, a.Enabled)
		}
		m.ExpectBegin()
		m.ExpectQuery("SELECT id, name").WithArgs(a.Name).WillReturnRows(rows)
		m.ExpectRollback()
		if _, err := readLegacyApp(context.Background(), source, a.Name); err == nil {
			t.Fatal("nonunique source accepted")
		}
		if err := m.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
		source.Close()
	}
}
