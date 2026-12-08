//go:build biscuitdevssh

package biscuit

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestDebugSSHOnlyAcceptsPinnedKeyAndDiagnostics(t *testing.T) {
	newKey := func() ssh.Signer {
		t.Helper()
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return signer
	}
	host, user, stranger := newKey(), newKey(), newKey()
	line := string(ssh.MarshalAuthorizedKey(user.PublicKey()))
	key, err := debugUserKey(line)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{line + line, `command="diagnose" ` + line, strings.Repeat("x", 2048), ""} {
		if _, err := debugUserKey(bad); err == nil {
			t.Fatal("accepted a key list, key options, or missing key")
		}
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	const result = "1-0039 driver=\"\" als_measurement=false\n"
	done := make(chan error, 1)
	go func() { done <- serveDebugSSH(l, host, key, result) }()
	t.Cleanup(func() { l.Close(); <-done })
	for _, tc := range []struct {
		name, login string
		auth        ssh.AuthMethod
	}{
		{"wrong key", debugSSHUser, ssh.PublicKeys(stranger)},
		{"root", "root", ssh.PublicKeys(user)},
		{"password", debugSSHUser, ssh.Password("password")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := ssh.Dial("tcp", l.Addr().String(), &ssh.ClientConfig{User: tc.login, Auth: []ssh.AuthMethod{tc.auth}, HostKeyCallback: ssh.FixedHostKey(host.PublicKey()), Timeout: time.Second})
			if err == nil {
				client.Close()
				t.Fatal("accepted unauthorized login")
			}
		})
	}
	for _, command := range []string{"diagnose; id", "", "diagnose"} {
		client, err := ssh.Dial("tcp", l.Addr().String(), &ssh.ClientConfig{User: debugSSHUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(user)}, HostKeyCallback: ssh.FixedHostKey(host.PublicKey()), Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if forwarded, err := client.Dial("tcp", "127.0.0.1:22"); err == nil {
			forwarded.Close()
			client.Close()
			t.Fatal("allowed port forwarding")
		}
		session, err := client.NewSession()
		if err != nil {
			client.Close()
			t.Fatal(err)
		}
		if command == "" {
			if err := session.Shell(); err == nil {
				t.Error("allowed an interactive shell")
			}
		} else if out, err := session.Output(command); command == "diagnose" && (err != nil || string(out) != result) {
			t.Errorf("diagnose output = %q, err = %v", out, err)
		} else if command != "diagnose" && (err == nil || len(out) != 0) {
			t.Errorf("accepted an unexpected command: output = %q, err = %v", out, err)
		}
		session.Close()
		client.Close()
	}
}
