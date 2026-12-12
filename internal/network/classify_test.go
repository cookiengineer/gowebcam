package network

import (
	"errors"
	"testing"
)

func TestIsNetworkError(t *testing.T) {
	tests := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("dial tcp 192.0.2.1:22: i/o timeout"), true},
		{errors.New("dial tcp: lookup example.invalid: no such host"), true},
		{errors.New("connect: no route to host"), true},
		{errors.New("read tcp: connection reset by peer"), true},
		{errors.New("ssh: handshake failed: ssh: unable to authenticate, attempted methods [none publickey]"), false},
		{errors.New("permission denied (publickey)"), false},
		{errors.New("dial tcp 127.0.0.1:22: connect: connection refused"), false},
		{errors.New("no such file"), false},
		{errors.New("open /etc/webcamd/known_hosts: no such file or directory"), false},
	}
	for _, tt := range tests {
		if got := IsNetworkError(tt.err); got != tt.want {
			t.Errorf("IsNetworkError(%v) = %v, want %v", tt.err, got, tt.want)
		}
	}
}
