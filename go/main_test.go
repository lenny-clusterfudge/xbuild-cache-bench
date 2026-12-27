package main

import (
	"encoding/json"
	"testing"

	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
)

func TestAdapt(t *testing.T) {
	adapter := caddyfile.Adapter{ServerType: httpcaddyfile.ServerType{}}
	config, _, err := adapter.Adapt([]byte(":8080 {\n\trespond \""+revision+"\"\n}\n"), nil)
	if err != nil || !json.Valid(config) {
		t.Fatalf("adapt failed: %v, %s", err, config)
	}
}
