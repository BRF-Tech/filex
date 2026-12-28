package sftpsrv_test

import (
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/brf-tech/filex/backend/internal/loginguard"
	"github.com/brf-tech/filex/backend/internal/model"
)

// SFTP shares the sign-in limit with every other password door: the peer's
// socket address is the client (SSH has no forwarded headers), and five wrong
// passwords lock the account for the right one too.
func TestWrongPasswordsLockTheAccountOverSFTP(t *testing.T) {
	hz := newHarness(t)
	hz.res.Guard = loginguard.New(hz.store)
	hz.user(t, "sftp@example.com")
	hz.storage(t, "main")

	for i := 0; i < 5; i++ {
		if _, err := hz.dial(t, "sftp@example.com", "wrong"); err == nil {
			t.Fatalf("attempt %d: a wrong password was accepted", i+1)
		}
	}
	if _, err := hz.dial(t, "sftp@example.com", testPassword); err == nil {
		t.Fatal("the right password got in while the account is locked")
	}
	acct, err := hz.store.GetLoginThrottle(t.Context(), model.LoginThrottleAccount, "sftp@example.com")
	if err != nil || acct == nil || acct.LockedUntil == nil {
		t.Fatalf("the account was not locked: %+v %v", acct, err)
	}
	if acct.LastProtocol != loginguard.ProtoSFTP || acct.LastIP != "127.0.0.1" {
		t.Fatalf("the attempt was filed under door %q address %q, want sftp / 127.0.0.1", acct.LastProtocol, acct.LastIP)
	}
}

// A client that hangs up while its login waits for its turn stops waiting.
func TestALoginNobodyWaitsForLeavesTheLine(t *testing.T) {
	hz := newHarness(t)
	g := loginguard.New(hz.store)
	g.MaxWait = 5 * time.Minute
	hz.res.Guard = g
	hz.user(t, "sftp@example.com")
	for range 5 {
		try, v := g.Begin(t.Context(), loginguard.Attempt{Identifier: "sftp@example.com", IP: "198.51.100.1"}, nil)
		if v.Blocked {
			t.Fatal("the account's places are free")
		}
		defer try.Release()
	}
	waiting := func(n int) {
		t.Helper()
		for end := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
			if _, w := g.InProgress(); w == n {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("never saw %d waiting", n)
			}
		}
	}
	nc, err := net.Dial("tcp", hz.addr)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _, _ = ssh.NewClientConn(nc, hz.addr, &ssh.ClientConfig{
			User: "sftp@example.com", Auth: []ssh.AuthMethod{ssh.Password(testPassword)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), // the key is generated per test
		})
	}()
	waiting(1)
	_ = nc.Close()
	<-done
	waiting(0)
}
