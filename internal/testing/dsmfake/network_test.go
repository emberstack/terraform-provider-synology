package dsmfake

import (
	"net/http/httptest"
	"net/url"
	"testing"
)

// The network handler declines SYNO.Core.System info without a type, the
// overview coresystem.go answers, so the families' order of registration
// does not decide who answers it; it takes the network part.
func TestServeNetworkDeclinesSystemOverview(t *testing.T) {
	t.Parallel()

	f := New(t)

	w := httptest.NewRecorder()
	if serveNetwork(f, w, "SYNO.Core.System.info", "info", url.Values{"version": {"1"}}) {
		t.Error("the network handler claimed SYNO.Core.System info without a type")
	}

	if w.Body.Len() != 0 {
		t.Errorf("the network handler answered the overview: %s", w.Body)
	}

	w = httptest.NewRecorder()
	if !serveNetwork(f, w, "SYNO.Core.System.info", "info", url.Values{"version": {"1"}, "type": {`"network"`}}) {
		t.Error("the network handler declined SYNO.Core.System info of type network")
	}

	if w.Body.Len() == 0 {
		t.Error("the network handler did not answer the network part of SYNO.Core.System info")
	}
}
