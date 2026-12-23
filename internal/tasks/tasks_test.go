package tasks

import (
	"strings"
	"testing"
)

func TestParseProcessJSONArrayAndSort(t *testing.T) {
	raw := []byte(`[
		{"pid":10,"name":"idle","cpu":0,"mem_mb":50},
		{"pid":20,"name":"heavy-mem","cpu":5.5,"mem_mb":400},
		{"pid":30,"name":"heavy-cpu","cpu":25.2,"mem_mb":120},
		{"pid":40,"name":"mid","cpu":5.5,"mem_mb":100}
	]`)
	got, err := ParseProcessJSON(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(got) != 4 {
		t.Fatalf("len = %d", len(got))
	}
	wantPIDs := []int{30, 20, 40, 10}
	for i, pid := range wantPIDs {
		if got[i].PID != pid {
			t.Fatalf("index %d pid = %d, want %d (all=%+v)", i, got[i].PID, pid, got)
		}
	}
}

func TestParseProcessJSONSingleAndEmpty(t *testing.T) {
	got, err := ParseProcessJSON([]byte(`{"pid":4,"name":"System","cpu":1.5,"mem_mb":12.3}`))
	if err != nil || len(got) != 1 || got[0].PID != 4 || got[0].Name != "System" {
		t.Fatalf("single = %+v err %v", got, err)
	}
	empty, err := ParseProcessJSON([]byte("   "))
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty = %+v err %v", empty, err)
	}
	nullList, err := ParseProcessJSON([]byte("null"))
	if err != nil || len(nullList) != 0 {
		t.Fatalf("null = %+v err %v", nullList, err)
	}
	if _, err := ParseProcessJSON([]byte("{bad")); err == nil {
		t.Fatal("expected error for bad JSON")
	}
}

func TestParseServiceJSON(t *testing.T) {
	arr, err := ParseServiceJSON([]byte(`[{"name":"Spooler","display_name":"Print Spooler","status":"Running"}]`))
	if err != nil || len(arr) != 1 || arr[0].Name != "Spooler" || arr[0].Status != "Running" {
		t.Fatalf("arr = %+v err %v", arr, err)
	}
	one, err := ParseServiceJSON([]byte(`{"name":"FiveMTools","display_name":"FiveM Tools","status":"Running"}`))
	if err != nil || len(one) != 1 || one[0].DisplayName != "FiveM Tools" {
		t.Fatalf("one = %+v err %v", one, err)
	}
	if _, err := ParseServiceJSON([]byte("[invalid")); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestValidators(t *testing.T) {
	if !ValidRequestID("req_1-AZ") || ValidRequestID("") || ValidRequestID(strings.Repeat("a", 65)) || ValidRequestID("bad id") || ValidRequestID("../x") {
		t.Fatal("ValidRequestID failed")
	}
	if !ValidServiceName("FiveM Tools-1.0_a") || ValidServiceName("") || ValidServiceName("   ") || ValidServiceName("bad;rm") || ValidServiceName("bad'quote") || ValidServiceName(strings.Repeat("s", 257)) {
		t.Fatal("ValidServiceName failed")
	}
	if !ValidServiceOp("start") || !ValidServiceOp("stop") || !ValidServiceOp("restart") || ValidServiceOp("delete") || ValidServiceOp("") {
		t.Fatal("ValidServiceOp failed")
	}
	if !ValidPID(1) || ValidPID(0) || ValidPID(-5) {
		t.Fatal("ValidPID failed")
	}
}
