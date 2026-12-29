package db

import (
	"net"
	"strings"
	"testing"
)

type fixtureConn struct {
	net.Conn
	source *strings.Reader
}

func (c fixtureConn) Read(buf []byte) (int, error) { return c.source.Read(buf) }

func TestMySQLTestReadLimit(t *testing.T) {
	if mysqlConfig(Profile{}, "").DialFunc == nil {
		t.Fatal("missing test dialer")
	}
	source := strings.NewReader("123456")
	conn := mysqlTestConn{Conn: fixtureConn{source: source}, remaining: 4}
	for _, size := range []int{2, 4} {
		if n, err := conn.Read(make([]byte, size)); n != 2 || err != nil {
			t.Fatalf("read %d, %v", n, err)
		}
	}
	if n, err := conn.Read(make([]byte, 1)); n != 0 || err == nil || source.Len() != 2 {
		t.Fatal("read past response limit")
	}
}

func TestPostgresProfileIgnoresAmbientCredentials(t *testing.T) {
	t.Setenv("PGPASSWORD", "ambient")
	t.Setenv("PGSERVICE", "")
	t.Setenv("PGDATABASE", "ambient")
	t.Setenv("PGOPTIONS", "-c search_path=ambient")
	p := Profile{Kind: "postgres", Host: "localhost", User: "reader", SSLMode: "disable"}
	_, dsn, err := dsnFor(p, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, pass := range []string{"", "stored"} {
		cfg, err := postgresConfig(p, dsn, pass)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Password != pass || cfg.Database != "" || len(cfg.RuntimeParams) > 0 {
			t.Fatal("inherited settings from the environment")
		}
	}
	t.Setenv("PGSERVICE", "unrelated")
	if _, err := postgresConfig(p, dsn, ""); err == nil || !strings.Contains(err.Error(), "PGSERVICE") {
		t.Fatal("did not reject inherited service before parsing")
	}
}
