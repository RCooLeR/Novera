package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// TestProfile checks connectivity and verifies that SQLite can read the schema.
func (s *Service) TestProfile(ctx context.Context, id string) (TestResult, error) {
	if err := ctx.Err(); err != nil {
		return TestResult{}, err
	}
	p, ok := s.profile(id)
	if !ok {
		return TestResult{}, errors.New("connection not found")
	}
	conn, err := s.open(p)
	if err != nil {
		if ctx.Err() != nil {
			return TestResult{}, ctx.Err()
		}
		return TestResult{OK: false, Message: cleanDBErr(err).Error()}, nil
	}
	defer conn.Close()
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if p.Kind == "sqlite" {
		var pinned *sql.Conn
		pinned, err = sqliteConnection(ctx, conn, p.File)
		if err == nil {
			err = pinned.Close()
		}
	} else {
		err = conn.PingContext(ctx)
	}
	if err != nil {
		if parent.Err() != nil {
			return TestResult{}, parent.Err()
		}
		if timeoutErr := databaseOperationTimeout(parent, ctx, "Database connection", connectTimeout); timeoutErr != nil {
			return TestResult{OK: false, Message: timeoutErr.Error()}, nil
		}
		return TestResult{OK: false, Message: cleanDBErr(err).Error()}, nil
	}
	return TestResult{OK: true, Message: "Connection OK"}, nil
}

func databaseOperationTimeout(parent, operation context.Context, label string, limit time.Duration) error {
	if err := parent.Err(); err != nil {
		return err
	}
	if errors.Is(operation.Err(), context.DeadlineExceeded) {
		return &databaseTimeoutError{label: label, limit: limit}
	}
	return nil
}

type databaseTimeoutError struct {
	label string
	limit time.Duration
}

func (e *databaseTimeoutError) Error() string {
	return fmt.Sprintf("%s timed out after %s", e.label, e.limit)
}
func (*databaseTimeoutError) Unwrap() error { return context.DeadlineExceeded }

func (s *Service) profile(id string) (Profile, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.profiles {
		if p.ID == id {
			return p, true
		}
	}
	return Profile{}, false
}

func (s *Service) open(p Profile) (*sql.DB, error) {
	pass := ""
	// Re-derive ownership at the point of use. Even a malformed in-memory or
	// hand-edited profile cannot make this service resolve another subsystem's
	// secret or carry a password to a changed connection scope.
	expected := dbCredentialRef(p)
	ref := strings.TrimSpace(p.SecretRef)
	if expected != "" && ref == expected {
		if s.secrets == nil {
			return nil, errors.New("database credential storage is unavailable")
		}
		var found bool
		var err error
		if checked, ok := s.secrets.(checkedSecretStore); ok {
			pass, found, err = checked.GetChecked(ref)
		} else {
			if err := secretStoreHealth(s.secrets); err != nil {
				return nil, fmt.Errorf("database credential storage is unavailable: %w", err)
			}
			pass, found = s.secrets.Get(ref)
		}
		if err != nil {
			return nil, fmt.Errorf("database credential could not be read: %w", err)
		}
		if !found || pass == "" {
			return nil, errors.New("database credential is missing or empty; connection was not attempted")
		}
	} else if expected != "" && strings.TrimSpace(p.ID) != "" && ref == legacyDBCredentialRef(p.ID) {
		// Legacy references are recognized as profile-owned for preservation and
		// deletion, but explicit password re-entry must bind a scoped ref before use.
		return nil, errors.New("database credential uses a quarantined legacy reference; re-enter the password before connecting")
	}
	if p.Kind == "mysql" {
		// Use the typed connector directly. Serializing and parsing a DSN
		// changes valid user names containing a colon.
		connector, err := mysqldriver.NewConnector(mysqlConfig(p, pass))
		if err != nil {
			return nil, errors.New("invalid MySQL connection settings")
		}
		return sql.OpenDB(connector), nil
	}
	driver, dsn, err := dsnFor(p, "")
	if err != nil {
		return nil, err
	}
	var conn *sql.DB
	if driver == "sqlite" {
		return openSQLite(dsn)
	} else if driver == "pgx" {
		cfg, err := postgresConfig(p, dsn, pass)
		if err != nil {
			return nil, err
		}
		conn = stdlib.OpenDB(*cfg)
	} else {
		conn, err = sql.Open(driver, dsn)
		if err != nil {
			return nil, err
		}
	}
	conn.SetMaxOpenConns(2)
	conn.SetConnMaxLifetime(time.Minute)
	return conn, nil
}

func postgresConfig(p Profile, dsn, pass string) (*pgx.ConnConfig, error) {
	// pgx reads the named service before it returns a configuration and has
	// no per-connection switch to ignore PGSERVICE. Never change process env.
	if os.Getenv("PGSERVICE") != "" {
		return nil, errors.New("start Novera without PGSERVICE to test a saved PostgreSQL profile")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, errors.New("invalid PostgreSQL connection settings")
	}
	// An empty password is intentional. Ignore inherited credentials, session
	// options and database names. Retain TLS retries only for the same host.
	cfg.Password = pass
	cfg.Database = p.Database
	clear(cfg.RuntimeParams)
	for _, fallback := range cfg.Fallbacks {
		if fallback.Host != cfg.Host || fallback.Port != cfg.Port {
			return nil, errors.New("a PostgreSQL profile must specify only one host")
		}
	}
	cfg.MaxProtocolMessageBodyLen = maxPostgresMessageBytes
	return cfg, nil
}

// credInDSN matches a "user:password@" credential pair in either a URL DSN
// (postgres://user:pass@host) or a Go-MySQL DSN (user:pass@tcp(host)/db) so the
// password can be redacted before any driver error reaches the UI.
var credInDSN = regexp.MustCompile(`(^|[/@])([^:/@\s]+):[^:@/\s]+@`)

// cleanDBErr redacts embedded credentials from a driver error.
func cleanDBErr(err error) error {
	if err == nil {
		return nil
	}
	msg := credInDSN.ReplaceAllString(err.Error(), "${1}${2}:***@")
	return errors.New(msg)
}

func databaseHost(host string) string {
	host = strings.TrimSpace(firstNonEmpty(host, "localhost"))
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && strings.Contains(host, ":") {
		return host[1 : len(host)-1]
	}
	return host
}

func dsnFor(p Profile, pass string) (driver, dsn string, err error) {
	switch p.Kind {
	case "sqlite":
		dsn, err := sqliteReadOnlyDSN(p.File)
		return "sqlite", dsn, err
	case "postgres":
		host := databaseHost(p.Host)
		port := p.Port
		if port == 0 {
			port = 5432
		}
		u := url.URL{
			Scheme: "postgres",
			User:   url.UserPassword(p.User, pass),
			Host:   net.JoinHostPort(host, fmt.Sprint(port)),
			Path:   "/" + p.Database,
		}
		// Secure-by-default: a network host requires hostname-verified TLS, while
		// loopback keeps the lenient `prefer` (most local servers have no TLS
		// configured). An explicit sslmode always wins, but insecure network modes
		// are logged so an opt-out is never silent.
		sslmode := strings.ToLower(strings.TrimSpace(p.SSLMode))
		if sslmode == "" {
			if isLoopbackHost(host) {
				sslmode = "prefer"
			} else {
				sslmode = "verify-full"
			}
		}
		if !isLoopbackHost(host) {
			switch sslmode {
			case "disable", "allow":
				log.Printf("db: profile %q connects to network host %s with sslmode=%s — credentials may be sent UNENCRYPTED (explicit opt-in)", p.Name, host, sslmode)
			case "prefer":
				log.Printf("db: profile %q connects to network host %s with sslmode=prefer — TLS is unverified and may fall back to UNENCRYPTED transport (explicit opt-in)", p.Name, host)
			case "require":
				log.Printf("db: profile %q connects to network host %s with sslmode=require — transport is encrypted but the server identity is NOT VERIFIED (explicit opt-in)", p.Name, host)
			case "verify-ca":
				log.Printf("db: profile %q connects to network host %s with sslmode=verify-ca — the certificate chain is checked but the hostname is NOT VERIFIED (explicit opt-in)", p.Name, host)
			}
		}
		q := url.Values{}
		q.Set("sslmode", sslmode)
		q.Set("passfile", "")
		u.RawQuery = q.Encode()
		return "pgx", u.String(), nil
	case "mysql":
		cfg := mysqlConfig(p, pass)
		return "mysql", cfg.FormatDSN(), nil
	default:
		return "", "", fmt.Errorf("unsupported kind %q", p.Kind)
	}
}

func mysqlConfig(p Profile, pass string) *mysqldriver.Config {
	host := databaseHost(p.Host)
	port := p.Port
	if port == 0 {
		port = 3306
	}
	// Build via the driver's typed config so credentials/db-name are escaped
	// and can't inject extra DSN params.
	cfg := mysqldriver.NewConfig()
	cfg.User = p.User
	cfg.Passwd = pass
	cfg.Net = "tcp"
	cfg.Addr = net.JoinHostPort(host, fmt.Sprint(port))
	cfg.DBName = p.Database
	cfg.Timeout = connectTimeout
	cfg.DialFunc = dialMySQLTest
	cfg.MultiStatements = false
	cfg.AllowAllFiles = false
	// Secure-by-default transport, mirroring the Postgres policy. The SSLMode
	// field is reused (Postgres vocabulary) so one UI control covers both: a
	// network host verifies TLS by default; loopback stays plaintext-friendly;
	// an explicit choice always wins. Insecure network opt-outs are logged.
	switch strings.ToLower(strings.TrimSpace(p.SSLMode)) {
	case "disable", "allow", "off", "false":
		// plaintext (explicit opt-in) — leave cfg.TLSConfig unset
		if !isLoopbackHost(host) {
			log.Printf("db: profile %q connects to network host %s WITHOUT TLS (explicit opt-in) — credentials sent unencrypted", p.Name, host)
		}
	case "verify-ca", "verify-full", "true":
		cfg.TLSConfig = "true" // encrypt + verify the server certificate
	case "require", "skip-verify":
		cfg.TLSConfig = "skip-verify" // encrypt, no strict cert verification
		if !isLoopbackHost(host) {
			log.Printf("db: profile %q connects to network host %s with unverified TLS (explicit opt-in)", p.Name, host)
		}
	default: // empty / unknown -> secure-by-default
		if !isLoopbackHost(host) {
			cfg.TLSConfig = "true" // encrypt and verify the server certificate
		}
	}
	return cfg
}

// isLoopbackHost reports whether host refers to the local machine, where
// plaintext DB transport is acceptable by default (local dev). Anything else is
// a network host whose credentials must be encrypted in transit by default.
func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "localhost" {
		return true
	}
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]") // strip IPv6 brackets
	if i := strings.IndexByte(h, '%'); i >= 0 {
		h = h[:i] // strip IPv6 zone id
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
