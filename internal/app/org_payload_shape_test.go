package app

import (
	"testing"

	"evesynapse/internal/app/module"
)

// TestOrgPayloadShapes: a stored record reads in the app's shape and as
// the bare ESI object a swarm peer can send; neither shape naming the
// organization is unreadable.
func TestOrgPayloadShapes(t *testing.T) {
	if p, ok := module.DecodeCorpPayload(`{"corp":{"name":"Late Corp","ticker":"LATE"},"alliance":{}}`); !ok || p.Corp.Name != "Late Corp" {
		t.Fatalf("app shape: %+v %v", p, ok)
	}
	if p, ok := module.DecodeCorpPayload(`{"name":"Effervescent Blue","ticker":"-E B-","member_count":10}`); !ok || p.Corp.Name != "Effervescent Blue" || p.Corp.Ticker != "-E B-" {
		t.Fatalf("bare ESI shape: %+v %v", p, ok)
	}
	if _, ok := module.DecodeCorpPayload(`{"corp":{}}`); ok {
		t.Fatal("a record naming no corporation read as one")
	}
	if p, ok := module.DecodeAlliancePayload(`{"name":"Goonswarm Federation","ticker":"CONDI"}`); !ok || p.Alliance.Name != "Goonswarm Federation" {
		t.Fatalf("bare alliance: %+v %v", p, ok)
	}
}
