package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHashAssetIDsIsLowercaseHexSHA256(t *testing.T) {
	got := hashAssetIDs([]string{"abc"})
	want := "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("hashAssetIDs([abc]) = %v, want [%s]", got, want)
	}
}

func TestHashAssetIDsKeepsOrderAndEncodesEmptyAsArray(t *testing.T) {
	if got := hashAssetIDs([]string{"a", "b"}); got[0] == got[1] {
		t.Fatalf("distinct IDs hashed alike: %v", got)
	}
	body, err := json.Marshal(pendingStagedAssetsResponse{
		CoverAssetHashes:  hashAssetIDs(nil),
		SampleAssetHashes: hashAssetIDs([]string{}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"coverAssetHashes":[],"sampleAssetHashes":[]}` {
		t.Fatalf("empty lists must encode as [], got %s", body)
	}
}

func TestPendingResponseCarriesNoRawIDs(t *testing.T) {
	body, _ := json.Marshal(pendingStagedAssetsResponse{CoverAssetHashes: hashAssetIDs([]string{"secret-id"})})
	if string(body) == "" || strings.Contains(string(body), "secret-id") {
		t.Fatalf("raw ID leaked: %s", body)
	}
}
