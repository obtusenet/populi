// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package serve

import (
	"testing"
	"time"
)

// stop waits for the server to stop, and says so if it does not.
func stop(t *testing.T, stopped chan error) {
	t.Helper()
	select {
	case err := <-stopped:
		if err != nil {
			t.Errorf("the server stopped with an error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the server did not stop")
	}
}
