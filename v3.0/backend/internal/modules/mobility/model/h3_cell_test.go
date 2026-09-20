package model

import (
	"encoding/json"
	"math"
	"testing"
)

func TestH3CellJSONIsBrowserSafeAndExact(t *testing.T) {
	original := H3Cell(math.MaxUint64)
	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "\"ffffffffffffffff\"" {
		t.Fatalf("unexpected JSON %s", raw)
	}
	var decoded H3Cell
	if err = json.Unmarshal(raw, &decoded); err != nil || decoded != original {
		t.Fatalf("decoded=%s err=%v", decoded, err)
	}
	for _, invalid := range []string{`123`, `""`, `"not-h3"`, `"10000000000000000"`, `null`} {
		if json.Unmarshal([]byte(invalid), &decoded) == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
}
