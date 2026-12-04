// Copyright (c) 2026 Obtuse Networking LLC
// SPDX-License-Identifier: MIT

package members

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// What the service tells scribe's editor (scribe-addons(5), FIELDS):
// the Access boxes' choices, and what to say of a page's access and of
// its mail, behind the i buttons.  Advice only: the pre-publish hook
// refuses what must be refused.  Nothing here is secret (the levels are
// on the subscribe page too), so it is answered to anyone.

// choiceOut is one of the Access boxes.
type choiceOut struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	Note  string `json:"note,omitempty"`
}

// handleLevels answers the levels, for the Access boxes.
func (s *Service) handleLevels(w http.ResponseWriter, site Site) {
	out := []choiceOut{}
	for _, l := range site.Access {
		c := choiceOut{Name: l.Name, Label: l.Label}
		var notes []string
		if len(l.Includes) > 0 {
			var inc []string
			for _, n := range l.Includes {
				lv, _ := site.Level(n)
				inc = append(inc, lv.Label)
			}
			notes = append(notes, "includes "+strings.Join(inc, ", "))
		}
		if l.Paid {
			notes = append(notes, "paid")
		}
		c.Note = strings.Join(notes, "; ")
		out = append(out, c)
	}
	writeJSON(w, http.StatusOK, out)
}

// infoIn is what the editor sends: the page as its details are.
type infoIn struct {
	Slug        string `json:"slug"`
	Frontmatter struct {
		Template string   `json:"template"`
		Access   []string `json:"access"`
		Flags    []string `json:"flags"`
	} `json:"frontmatter"`
}

// infoOut is what to say of a field: text, or an error.
type infoOut struct {
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
}

// handleDescribe answers what to say of a page's access or of its tags
// (whether it is mailed).
func (s *Service) handleDescribe(w http.ResponseWriter, r *http.Request, site Site, field string) {
	var in infoIn
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "the body is not the page's details as JSON")
		return
	}
	fm := in.Frontmatter
	switch field {
	case "access":
		writeJSON(w, http.StatusOK, describeAccess(site, fm.Access))
	case "tags":
		writeJSON(w, http.StatusOK, infoOut{Text: describeMail(site, fm.Template, fm.Flags, fm.Access)})
	default:
		writeErr(w, http.StatusNotFound, "no such field")
	}
}

// describeAccess says who can read a page with this access.
func describeAccess(site Site, names []string) infoOut {
	if len(names) == 0 {
		return infoOut{Text: "Public: anyone can read this page."}
	}
	var unknown []string
	for _, n := range names {
		if _, ok := site.Level(n); !ok {
			unknown = append(unknown, n)
		}
	}
	if len(unknown) > 0 {
		return infoOut{Error: "Not a level of the site: " + strings.Join(unknown, ", ") + ". Nobody can read the page for it, and it cannot be published until it is unticked."}
	}
	var labels []string
	for _, l := range site.Reach(names) {
		labels = append(labels, l.Label)
	}
	return infoOut{Text: "Readable by the members of: " + strings.Join(labels, ", ") + "."}
}

// describeMail says whether the page's first publish is mailed to the
// members; "" when the site mails nothing.
func describeMail(site Site, typ string, flags, access []string) string {
	var types []string
	if site.Membership.Mail != nil {
		types = site.Membership.Mail.Types
	}
	if len(types) == 0 {
		return ""
	}
	if typ == "" {
		typ = "page"
	}
	switch {
	case !slices.Contains(types, typ):
		return "Not mailed to the members: only pages of the types " + strings.Join(types, ", ") + " are (membership.yaml mail: types)."
	case slices.Contains(flags, NoMailFlag):
		return "Not mailed to the members: it has the flag #" + NoMailFlag + "."
	case access != nil && len(site.Reach(access)) == 0:
		return "Not mailed: no member can read it."
	case access != nil:
		return "Mailed to the members who can read it, when it is first published."
	}
	return "Mailed to the members, when it is first published."
}

// The pages' script (populi-setup(7)), which fills the members'
// pages: the service's, so a theme does not carry a copy.
//
//go:embed static/members.js
var script []byte

// serveScript answers the pages' script.
func serveScript(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/javascript; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "members.js", time.Time{}, bytes.NewReader(script))
}
