package main

import (
	"testing"

	"modhangar-manager/core"
)

func TestLatest(t *testing.T) {
	page := &core.Entry{ID: "x", Version: "2.1"}
	for _, c := range []struct {
		p    core.Proposal
		page *core.Entry
		want string
	}{
		{core.Proposal{}, page, "2.1"},
		{core.Proposal{Version: "2.0"}, page, "2.0"}, // its name says so
		{core.Proposal{Patch: true}, page, ""},
		{core.Proposal{}, nil, ""},
		{core.Proposal{}, &core.Entry{ID: "x"}, ""},
	} {
		p := c.p
		if latest(&p, c.page); p.Version != c.want || p.Guess != (c.p.Version == "" && c.want != "") {
			t.Errorf("%+v", p)
		}
	}
}
