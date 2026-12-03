// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package signet

import (
	"encoding/json"
	"fmt"
)

// Role is what a user may do in the editor.  It comes from the session's
// claims, as signet sends them: claims.role is one
// string naming the role.
type Role string

const (
	// RolePublisher may do everything.  It is also the role of a user
	// about whom nothing is said.
	RolePublisher Role = "publisher"
	// RoleEditor may do everything but put a page on the site or take
	// one off it.
	RoleEditor Role = "editor"
	// RoleContributor may write pages: create, save, reload, restore
	// from the history, upload images.
	RoleContributor Role = "contributor"
)

// RoleClaim is the key in the claims that names the role.
const RoleClaim = "role"

// RoleOf works out the role from a session's claims, and says in words
// how it got there, for the log.
//
//   - No claims, no "role" key, or "role": null: nothing was said,
//     so nothing is taken away: publisher.
//   - "role" is exactly one of the three names: that role.
//   - Anything else (an unknown name, another case, a list, a number,
//     an empty string): a role was meant, and the least is given:
//     contributor.
func RoleOf(claims map[string]any) (Role, string) {
	v, ok := claims[RoleClaim]
	if !ok || v == nil {
		return RolePublisher, "no role claim: publisher"
	}
	if s, isString := v.(string); isString {
		switch r := Role(s); r {
		case RolePublisher, RoleEditor, RoleContributor:
			return r, "role " + s
		}
		return RoleContributor, fmt.Sprintf("unknown role %q: contributor", s)
	}
	raw, _ := json.Marshal(v)
	return RoleContributor, fmt.Sprintf("unknown role %s (not a string): contributor", raw)
}
