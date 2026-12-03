// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// The sendmail provider: the system's mail service, through its
// sendmail(8).  Its bounces come back as mail, to the envelope sender:
// with mail.bounces set, an address of its own for each message (VERP),
// which the mail service hands to "populi bounce".

func init() {
	registerProvider("sendmail", func(m Mail) (Provider, error) {
		return sendmailProvider{path: m.SendmailPath()}, nil
	})
}

type sendmailProvider struct{ path string }

func (sendmailProvider) Name() string { return "sendmail" }

// exTempFail is sendmail's exit status for a failure that may pass
// (sysexits(3) EX_TEMPFAIL).
const exTempFail = 75

func (p sendmailProvider) Send(ctx context.Context, m Outgoing) (string, error) {
	// -i: a line of a single dot does not end the message; -f: the
	// envelope sender, where bounces go; "--" before the recipient.
	cmd := exec.CommandContext(ctx, p.path, "-i", "-f", m.Envelope, "--", m.To)
	cmd.Stdin = bytes.NewReader(m.Message)
	out, runErr := cmd.CombinedOutput()
	if runErr == nil {
		return "", nil
	}
	err := fmt.Errorf("%s to %s: %v: %s", p.path, m.To, runErr, strings.TrimSpace(string(out)))
	var exit *exec.ExitError
	if errors.As(runErr, &exit) && exit.ExitCode() == exTempFail || ctx.Err() != nil {
		return "", TemporaryError{err}
	}
	return "", err
}
