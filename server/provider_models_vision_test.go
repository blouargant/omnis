package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProviderModelInfoMapsVision(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[
			{"model_name":"seer","model_info":{"mode":"chat","max_input_tokens":1000,"supports_vision":true}},
			{"model_name":"blind","model_info":{"mode":"chat","max_input_tokens":1000}}]}`))
	}))
	defer srv.Close()

	infos, err := fetchLiteLLMModelInfo(context.Background(), "", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, i := range infos {
		got[i.ID] = i.Vision
	}
	if !got["seer"] || got["blind"] {
		t.Fatalf("vision = %v", got)
	}
}
