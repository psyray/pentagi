package providers

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestListenerPorts(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		cmd  string
		want []string
	}{
		{"nc lvnp", "nc -lvnp 4444", []string{"4444"}},
		{"nc with -p", "nc -l -p 9001", []string{"9001"}},
		{"ncat", "ncat -l 8080", []string{"8080"}},
		{"socat", "socat TCP-LISTEN:8000,fork -", []string{"8000"}},
		{"python http server", "python3 -m http.server 8001", []string{"8001"}},
		{"not a listener", "curl -s http://10.0.0.1:8080/", nil},
		{"out of range ignored", "nc -l 99999", nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, listenerPorts(tc.cmd))
		})
	}
}

func TestResultPaths(t *testing.T) {
	t.Parallel()

	assert.Equal(t,
		[]string{"/work/results/scan.txt", "/work/results/loot/creds.txt"},
		resultPaths("cat /work/results/scan.txt; ls /work/results/loot/creds.txt."))
	assert.Nil(t, resultPaths("no results here"))
}
