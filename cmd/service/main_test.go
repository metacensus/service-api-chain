package main

import (
	"testing"
	"time"

	"github.com/metacensus/service-api-chain/internal/config"
)

func TestServiceConfig_DeviceLinks(t *testing.T) {
	now := func() time.Time { return time.Unix(0, 0) }
	got := serviceConfig(nil, config.Service{AllowedOrigins: []string{"https://app.example"}}, now)
	if got.DeviceLinks == nil {
		t.Fatal("DeviceLinks is nil: the device-link routes would answer 503")
	}
	if got.Now == nil || !got.Now().Equal(now()) {
		t.Fatal("Now is not the clock the links expire against")
	}
}
