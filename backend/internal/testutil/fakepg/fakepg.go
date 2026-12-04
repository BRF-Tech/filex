// Package fakepg is a Postgres server that speaks just enough of the wire
// protocol for a test of how filex connects: each connection's startup is
// answered the way the test says - refused with a SQLSTATE, as a server that
// is still starting (57P03) or a wrong password (28P01) refuses it, or let in
// to a session that answers pings. It runs no SQL; a migration against it
// fails.
package fakepg

import (
	"fmt"
	"net"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
)

// Answer says how the n-th connection (from 1) is answered: an error refuses
// it with that error, nil lets it in.
type Answer func(n int) *pgproto3.ErrorResponse

// Server is a listening fake Postgres on 127.0.0.1.
type Server struct {
	ln     net.Listener
	answer Answer

	mu    sync.Mutex
	conns int
	open  map[net.Conn]struct{}
}

// Start listens on a free loopback port until t ends.
func Start(t testing.TB, answer Answer) *Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{ln: ln, answer: answer, open: map[net.Conn]struct{}{}}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns++
			n := s.conns
			s.open[c] = struct{}{}
			s.mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					s.mu.Lock()
					delete(s.open, c)
					s.mu.Unlock()
					_ = c.Close()
				}()
				s.serve(c, n)
			}()
		}
	}()
	t.Cleanup(func() {
		// A session a client left open would hold Wait forever.
		_ = ln.Close()
		s.mu.Lock()
		for c := range s.open {
			_ = c.Close()
		}
		s.mu.Unlock()
		wg.Wait()
	})
	return s
}

// DSN is a pgx DSN for the server, without TLS (the server offers none).
func (s *Server) DSN() string {
	return fmt.Sprintf("postgres://filex:filex@%s/filex?sslmode=disable", s.ln.Addr())
}

// Conns is how many connections the server has taken so far.
func (s *Server) Conns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns
}

// Fatal is the error a Postgres server refuses a connection with.
func Fatal(code, message string) *pgproto3.ErrorResponse {
	return &pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: message}
}

// StartingUp is a server between its first start and its real one.
func StartingUp() *pgproto3.ErrorResponse {
	return Fatal("57P03", "the database system is starting up")
}

// WrongPassword is a server that knows the user and not the password.
func WrongPassword() *pgproto3.ErrorResponse {
	return Fatal("28P01", `password authentication failed for user "filex"`)
}

func (s *Server) serve(c net.Conn, n int) {
	be := pgproto3.NewBackend(c, c)
	msg, err := be.ReceiveStartupMessage()
	if err != nil {
		return
	}
	if _, ok := msg.(*pgproto3.SSLRequest); ok {
		if _, err := c.Write([]byte("N")); err != nil {
			return
		}
		if msg, err = be.ReceiveStartupMessage(); err != nil {
			return
		}
	}
	if _, ok := msg.(*pgproto3.StartupMessage); !ok {
		return
	}
	if e := s.answer(n); e != nil {
		be.Send(e)
		_ = be.Flush()
		return
	}
	be.Send(&pgproto3.AuthenticationOk{})
	be.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "16.0"})
	be.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
	be.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
	be.Send(&pgproto3.BackendKeyData{ProcessID: uint32(n), SecretKey: 1})
	be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if be.Flush() != nil {
		return
	}
	for {
		m, err := be.Receive()
		if err != nil {
			return
		}
		switch m.(type) {
		case *pgproto3.Query:
			// pgx pings with "-- ping": an empty query.
			be.Send(&pgproto3.EmptyQueryResponse{})
			be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			if be.Flush() != nil {
				return
			}
		default:
			// Terminate, or anything this fake does not speak.
			return
		}
	}
}
