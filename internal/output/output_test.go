package output

import (
	"bytes"
	"math"
	"strings"
	"testing"
)

func TestEmitMatchesPythonGolden(t *testing.T) {
	payload := Obj(
		"torrents", []any{
			Obj("hash", "abc", "progress", 1.0, "size", 2048, "complete", true),
			Obj("name", "電影", "progress", 0.5, "note", nil),
		},
		"errors", []any{"boom"},
	)
	const golden = "{\n  \"torrents\": [\n    {\n      \"hash\": \"abc\",\n      \"progress\": 1.0,\n      \"size\": 2048,\n      \"complete\": true\n    },\n    {\n      \"name\": \"電影\",\n      \"progress\": 0.5,\n      \"note\": null\n    }\n  ],\n  \"errors\": [\n    \"boom\"\n  ]\n}\n"
	var buf bytes.Buffer
	if err := Emit(&buf, payload); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	if buf.String() != golden {
		t.Fatalf("output mismatch\nwant: %q\n got: %q", golden, buf.String())
	}
}

func TestEmitScalarsAndErrorsDefault(t *testing.T) {
	payload := Obj(
		"z", []any{int64(1), 2.5, 1e16, 1e-5, math.Copysign(0, -1), true, false, nil, []any{}, Obj(), Obj("k", "v")},
		"text", "電影 / quote\" back\\slash\nline\ttab",
		"nested", Obj("flag", true),
	)
	const golden = "{\n  \"z\": [\n    1,\n    2.5,\n    1e+16,\n    1e-05,\n    -0.0,\n    true,\n    false,\n    null,\n    [],\n    {},\n    {\n      \"k\": \"v\"\n    }\n  ],\n  \"text\": \"電影 / quote\\\" back\\\\slash\\nline\\ttab\",\n  \"nested\": {\n    \"flag\": true\n  },\n  \"errors\": []\n}\n"
	var buf bytes.Buffer
	if err := Emit(&buf, payload); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	if buf.String() != golden {
		t.Fatalf("output mismatch\nwant: %q\n got: %q", golden, buf.String())
	}
}

func TestEmitPreservesExistingErrorsPosition(t *testing.T) {
	payload := Obj("errors", []any{"x"}, "a", 1)
	var buf bytes.Buffer
	if err := Emit(&buf, payload); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	want := "{\n  \"errors\": [\n    \"x\"\n  ],\n  \"a\": 1\n}\n"
	if buf.String() != want {
		t.Fatalf("got %q want %q", buf.String(), want)
	}
}

func TestEmitNullErrorsBecomesEmptyList(t *testing.T) {
	var buf bytes.Buffer
	if err := Emit(&buf, Obj("errors", nil, "a", 1)); err != nil {
		t.Fatalf("Emit: %v", err)
	}
	if !strings.Contains(buf.String(), `"errors": []`) {
		t.Fatalf("expected empty errors list, got %q", buf.String())
	}
}

func TestObjectOrderRules(t *testing.T) {
	o := Obj("a", 1, "b", 2)
	o.Set("a", 10)
	o.Set("c", 3)
	o.SetDefault("b", 99)
	if got := o.Index("c"); got != 2 {
		t.Fatalf("index c = %d", got)
	}
	if v, _ := o.Get("a"); v != 10 {
		t.Fatalf("a = %v", v)
	}
	if v, _ := o.Pop("b"); v != 2 {
		t.Fatalf("pop b = %v", v)
	}
	if len(o) != 2 || o[0].Key != "a" || o[1].Key != "c" {
		t.Fatalf("order changed: %+v", o)
	}
}

func TestDecodePreservesOrderAndNumbers(t *testing.T) {
	value, err := Decode([]byte(`{"b":1,"a":{"n":1.5,"s":"x\u00e9\n"},"arr":[true,null,2]}`))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	obj := value.(Object)
	if obj[0].Key != "b" || obj[1].Key != "a" || obj[2].Key != "arr" {
		t.Fatalf("key order = %v", obj)
	}
	if v, _ := obj.Get("b"); v != int64(1) {
		t.Fatalf("b = %T %v", v, v)
	}
	nested, _ := obj.Get("a")
	nestedObj := nested.(Object)
	if v, _ := nestedObj.Get("n"); v != 1.5 {
		t.Fatalf("n = %v", v)
	}
	if v, _ := nestedObj.Get("s"); v != "xé\n" {
		t.Fatalf("s = %q", v)
	}
}

func TestDecodeErrors(t *testing.T) {
	if _, err := Decode([]byte("")); err == nil {
		t.Fatal("expected error for empty input")
	}
	if _, err := Decode([]byte("{bad")); err == nil {
		t.Fatal("expected error for malformed object")
	}
}

func TestMarshalFloatFormatting(t *testing.T) {
	cases := []struct {
		value float64
		want  string
	}{
		{1.0, "1.0"},
		{0.5, "0.5"},
		{123.45, "123.45"},
		{1e16, "1e+16"},
		{1e-5, "1e-05"},
		{math.Copysign(0, -1), "-0.0"},
		{0.0001, "0.0001"},
		{1e15, "1000000000000000.0"},
	}
	for _, tc := range cases {
		got, err := Marshal(tc.value)
		if err != nil {
			t.Fatalf("Marshal(%v): %v", tc.value, err)
		}
		if string(got) != tc.want {
			t.Errorf("Marshal(%v) = %s, want %s", tc.value, got, tc.want)
		}
	}
}
