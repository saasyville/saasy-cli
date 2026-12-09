package ticket

import (
	"encoding/json"
	"strings"
	"testing"
)

// A version 6 record takes, in place, the fingerprint and the count of the
// studio's list a run read, written through the store and read back, an
// empty list's count among them; the read refuses either without the other,
// a fingerprint that is no SHA-256 in lower-case hex, and a count below 0. A
// record without them holds neither.
func TestARunRecordKeepsTheScanListsFingerprintAndCount(t *testing.T) {
	t.Parallel()
	svc := newTestService(t, "p")
	empty := 0
	sum := strings.Repeat("e3", 32)
	rec := &RunRecord{RunID: "0b5c1c9e-6a53-4c5e-9a55-2f4c8a1d7e34", Ticket: "ex-3f9a1c2", RunEntry: claude, Attempt: AttemptFirst, StartedAt: svc.now(),
		ScanListDigest: sum, ScanListCount: &empty, BuilderPart: BuilderPart{Builder: "b"}}
	if err := svc.WriteRun(t.Context(), rec); err != nil {
		t.Fatalf("a record with the list's fingerprint and count is refused: %v", err)
	}
	back, err := svc.Store.ReadRun(rec.RunID)
	if err != nil || back.ScanListDigest != sum || back.ScanListCount == nil || *back.ScanListCount != 0 {
		t.Errorf("read back: %+v, %v", back, err)
	}
	raw, err := json.Marshal(back)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"scan_list_count":0`) {
		t.Errorf("an empty list's count is not written: %s", raw)
	}
	for _, c := range []struct{ name, old, new string }{
		{"a fingerprint with no count", `,"scan_list_count":0`, ""},
		{"a count with no fingerprint", `"scan_list_digest":"` + sum + `",`, ""},
		{"a fingerprint in capitals", sum, strings.ToUpper(sum)},
		{"a short fingerprint", sum, sum[:40]},
		{"a count below 0", `"scan_list_count":0`, `"scan_list_count":-1`},
		{"a count that is no whole number", `"scan_list_count":0`, `"scan_list_count":"3"`},
	} {
		changed := strings.Replace(string(raw), c.old, c.new, 1)
		if changed == string(raw) {
			t.Fatalf("%s: the record holds no %s", c.name, c.old)
		}
		if _, err := ValidateRunJSON([]byte(changed)); err == nil {
			t.Errorf("%s is read", c.name)
		}
	}
	bare := strings.Replace(strings.Replace(string(raw), `"scan_list_digest":"`+sum+`",`, "", 1), `,"scan_list_count":0`, "", 1)
	if r, err := ValidateRunJSON([]byte(bare)); err != nil || r.ScanListDigest != "" || r.ScanListCount != nil {
		t.Errorf("a record without the list: %+v, %v", r, err)
	}
}
