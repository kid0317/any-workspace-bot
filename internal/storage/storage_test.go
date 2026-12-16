package storage

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/kid0317/any-workspace-bot/internal/config"
	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func mockStore(t *testing.T) (*Store, sqlmock.Sqlmock) {
	t.Helper()
	db, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	// SQL behavior tests use an explicitly admitted schema. Fresh-install
	// ownership and legacy rejection are covered separately in standalone_test.
	return &Store{DB: db, database: config.Database{Name: config.DevelopmentDatabase, AdoptionManifest: "fixture-adoption"}}, m
}

var columns = []string{"id", "name", "feishu_app_id", "feishu_app_secret", "workspace_dir", "workspace_mode", "model", "reasoning_effort", "group_message_trigger_mode", "enabled"}

func appRow(a domain.App) *sqlmock.Rows {
	return sqlmock.NewRows(columns).AddRow(a.ID, a.Name, a.FeishuAppID, a.FeishuAppSecret, a.WorkspaceDir, a.WorkspaceMode, a.Model, a.ReasoningEffort, a.GroupMessageTriggerMode, a.Enabled)
}
func sample(t *testing.T) domain.App {
	return domain.App{ID: "fixture-id", Name: "child-fixture", FeishuAppID: "cli_fixture", FeishuAppSecret: "fixture-secret", WorkspaceDir: t.TempDir(), WorkspaceMode: "work", Model: "fixture-model", ReasoningEffort: "high", GroupMessageTriggerMode: "all", Enabled: false}
}
func TestListAppsPreservesDisabled(t *testing.T) {
	s, m := mockStore(t)
	a := sample(t)
	m.ExpectQuery("SELECT id, name").WillReturnRows(appRow(a))
	got, err := s.ListApps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != a {
		t.Fatal("app fields changed")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestMigrationRejectsWrongConfiguredDatabaseBeforeSQL(t *testing.T) {
	s, m := mockStore(t)
	s.database.Name = "mysql"
	if s.Migrate(context.Background()) == nil {
		t.Fatal("unsafe target accepted")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestMigrationRejectsWrongActualDatabase(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery(regexp.QuoteMeta("SELECT DATABASE()")).WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow("old_db"))
	if s.Migrate(context.Background()) == nil {
		t.Fatal("actual target mismatch accepted")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestMigrationFirstApplyAndIdempotence(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{false: "first", true: "repeat"}[existing], func(t *testing.T) {
			s, m := mockStore(t)
			ms := migrationFiles()
			if len(ms) == 0 {
				t.Fatal("no migration")
			}
			m.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow(config.DevelopmentDatabase))
			m.ExpectExec("CREATE TABLE IF NOT EXISTS anybot_schema_migrations").WillReturnResult(sqlmock.NewResult(0, 0))
			for _, v := range ms {
				rows := sqlmock.NewRows([]string{"checksum"})
				if existing {
					rows.AddRow(v.Checksum)
				}
				m.ExpectQuery("SELECT checksum").WithArgs(v.Name).WillReturnRows(rows)
				if !existing {
					for _, statement := range strings.Split(v.SQL, ";") {
						if statement = strings.TrimSpace(statement); statement != "" {
							m.ExpectExec(regexp.QuoteMeta(statement)).WillReturnResult(sqlmock.NewResult(0, 0))
						}
					}
					m.ExpectExec("INSERT INTO anybot_schema_migrations").WithArgs(v.Name, v.Checksum).WillReturnResult(sqlmock.NewResult(0, 1))
				}
			}
			if err := s.Migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := m.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestVerifySchemaRejectsChecksumDrift(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow(config.DevelopmentDatabase))
	m.ExpectQuery("SELECT checksum").WithArgs(migrationFiles()[0].Name).WillReturnRows(sqlmock.NewRows([]string{"checksum"}).AddRow("wrong"))
	if s.VerifySchema(context.Background()) == nil {
		t.Fatal("drift accepted")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestImportTargetPreservesDisabledAndIsIdempotent(t *testing.T) {
	for _, existing := range []bool{false, true} {
		s, m := mockStore(t)
		a := sample(t)
		m.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow(config.DevelopmentDatabase))
		m.ExpectBegin()
		rows := sqlmock.NewRows(columns)
		if existing {
			rows = appRow(a)
		}
		m.ExpectQuery(regexp.QuoteMeta("SELECT "+appColumns+" FROM apps WHERE id = ? OR name = ? OR feishu_app_id = ?")+"$").WithArgs(a.ID, a.Name, a.FeishuAppID).WillReturnRows(rows)
		if !existing {
			m.ExpectExec("INSERT INTO apps").WithArgs(a.ID, a.Name, a.FeishuAppID, a.FeishuAppSecret, a.WorkspaceDir, a.WorkspaceMode, a.Model, a.ReasoningEffort, a.GroupMessageTriggerMode, false).WillReturnResult(sqlmock.NewResult(0, 1))
		}
		m.ExpectCommit()
		res, err := s.ImportApp(context.Background(), a)
		if err != nil {
			t.Fatal(err)
		}
		if res.Created == existing {
			t.Fatal("idempotent result incorrect")
		}
		if err := m.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}
func TestImportRejectsIdentityAndValueConflicts(t *testing.T) {
	for _, identity := range []bool{false, true} {
		s, m := mockStore(t)
		a := sample(t)
		other := a
		if identity {
			other.FeishuAppID = "cli_other"
		} else {
			other.Model = "changed"
		}
		m.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow(config.DevelopmentDatabase))
		m.ExpectBegin()
		m.ExpectQuery(regexp.QuoteMeta("SELECT "+appColumns+" FROM apps WHERE id = ? OR name = ? OR feishu_app_id = ?")+"$").WithArgs(a.ID, a.Name, a.FeishuAppID).WillReturnRows(appRow(other))
		m.ExpectRollback()
		_, err := s.ImportApp(context.Background(), a)
		if !errors.Is(err, ErrImportConflict) {
			t.Fatalf("expected conflict, got %v", err)
		}
		if err := m.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}
func TestImportRejectsSameDatabaseBeforeConnecting(t *testing.T) {
	s, m := mockStore(t)
	_, err := s.ImportLegacy(context.Background(), config.Database{Name: config.DevelopmentDatabase}, "fixture", nil)
	if err == nil {
		t.Fatal("same database accepted")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestSourceImportUsesReadOnlyTransactionAndPreservesFields(t *testing.T) {
	source, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	a := sample(t)
	m.ExpectBegin()
	m.ExpectQuery("SELECT id, name").WithArgs(a.Name).WillReturnRows(appRow(a))
	m.ExpectRollback()
	got, err := readLegacyApp(context.Background(), source, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	if got != a {
		t.Fatal("source fields changed")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationRefusesChecksumDriftWithoutDDL(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow(config.DevelopmentDatabase))
	m.ExpectExec("CREATE TABLE IF NOT EXISTS anybot_schema_migrations").WillReturnResult(sqlmock.NewResult(0, 0))
	m.ExpectQuery("SELECT checksum").WithArgs(migrationFiles()[0].Name).WillReturnRows(sqlmock.NewRows([]string{"checksum"}).AddRow("drift"))
	if s.Migrate(context.Background()) == nil {
		t.Fatal("migration drift accepted")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
func TestStorageErrorsNeverReturnDriverDetails(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery("SELECT id, name").WillReturnError(errors.New("password=DO_NOT_ECHO"))
	_, err := s.ListApps(context.Background())
	if err == nil || regexp.MustCompile("DO_NOT_ECHO").MatchString(err.Error()) {
		t.Fatal("unsafe driver error")
	}
}

func TestVerifySchemaCloseErrorIsSafe(t *testing.T) {
	s, m := mockStore(t)
	m.ExpectQuery("SELECT DATABASE").WillReturnRows(sqlmock.NewRows([]string{"database"}).AddRow(config.DevelopmentDatabase))
	for _, v := range migrationFiles() {
		m.ExpectQuery("SELECT checksum").WithArgs(v.Name).WillReturnRows(sqlmock.NewRows([]string{"checksum"}).AddRow(v.Checksum))
	}
	m.ExpectQuery("SELECT id, name").WillReturnRows(sqlmock.NewRows(columns).CloseError(errors.New("DO_NOT_ECHO_DRIVER")))
	if err := s.VerifySchema(context.Background()); err == nil || regexp.MustCompile("DO_NOT_ECHO").MatchString(err.Error()) {
		t.Fatal("verify schema close error was not safely classified")
	}
	if err := m.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
