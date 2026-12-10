package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSubGatewayExplainsChannelRouteGroupConflict(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"Edit the routing group before editing its channels here"}}`))
	}))
	defer server.Close()

	source := controlSource{sourceView: sourceView{ID: "source", Base: server.URL}, Key: "admin"}
	_, status, err := subGateway(context.Background(), source, http.MethodPost, "/v1/temporary-channels", nil)
	if status != http.StatusBadRequest || err == nil || !strings.Contains(err.Error(), "该渠道属于路由分组") {
		t.Fatalf("route-group conflict was not explained: status=%d err=%v", status, err)
	}
}
