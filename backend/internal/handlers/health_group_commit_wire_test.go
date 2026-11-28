package handlers

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"

	"github.com/go-sql-driver/mysql"
	dbstore "yihe-care/internal/db"
)

// Intercept only a real COMMIT command on the fixture's connection. Read the
// server OK packet (proof the server committed), then discard it and return EOF
// to the production driver. No synthetic COMMIT or fake durability response.
type dropCommitAckConn struct {
	net.Conn
	armed    *atomic.Bool
	drop     bool
	observed chan<- error
}

func (c *dropCommitAckConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err == nil && n == len(p) && len(p) == 11 && p[0] == 7 && p[1] == 0 && p[2] == 0 && p[3] == 0 && p[4] == 3 && string(p[5:]) == "COMMIT" && c.armed.CompareAndSwap(true, false) {
		c.drop = true
	}
	return n, err
}
func (c *dropCommitAckConn) Read(p []byte) (int, error) {
	if !c.drop {
		return c.Conn.Read(p)
	}
	c.drop = false
	var header [4]byte
	_, err := io.ReadFull(c.Conn, header[:])
	if err == nil {
		n := int(header[0]) | int(header[1])<<8 | int(header[2])<<16
		if n < 1 || n > 4096 || header[3] != 1 {
			err = errors.New("unexpected COMMIT response packet")
		} else {
			body := make([]byte, n)
			_, err = io.ReadFull(c.Conn, body)
			if err == nil && body[0] != 0 {
				err = errors.New("server did not return COMMIT OK")
			}
		}
	}
	c.observed <- err
	c.Conn.Close()
	return 0, io.ErrUnexpectedEOF
}

func healthCommitAckDropPool(t *testing.T, fixture *dbstore.Database) (*dbstore.Database, *atomic.Bool, <-chan error) {
	t.Helper()
	cfg, err := mysql.ParseDSN(os.Getenv("TEST_MYSQL_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLSConfig != "" && cfg.TLSConfig != "false" {
		t.Skip("packet fault requires isolated non-TLS MySQL fixture")
	}
	var schema string
	if err = fixture.QueryRowContext(t.Context(), "SELECT DATABASE()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	network, address := cfg.Net, cfg.Addr
	if network != "unix" && network != "tcp" {
		t.Skip("packet fault requires native Unix/TCP fixture")
	}
	armed := new(atomic.Bool)
	observed := make(chan error, 1)
	name := "lostack_" + schema
	mysql.RegisterDialContext(name, func(ctx context.Context, _ string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return &dropCommitAckConn{Conn: c, armed: armed, observed: observed}, nil
	})
	t.Cleanup(func() { mysql.DeregisterDialContext(name) })
	cfg.Net = name
	cfg.DBName = schema
	pool, err := dbstore.OpenMySQL(t.Context(), cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pool.Close(); err != nil {
			t.Error(err)
		}
	})
	return pool, armed, observed
}
