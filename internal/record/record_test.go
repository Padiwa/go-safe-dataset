package record

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestParseKeepsOrderAndRoundTrips(t *testing.T) {
	in := `{"z":1,"a":"xé","m":[1,2],"n":null,"b":true}`
	r, err := Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Keys(), ","); got != "z,a,m,n,b" {
		t.Fatalf("key order = %s", got)
	}
	b, err := r.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"z":1,"a":"xé","m":[1,2],"n":null,"b":true}` {
		t.Fatalf("round trip = %s", b)
	}
}

func TestParseRejects(t *testing.T) {
	for _, in := range []string{`[1]`, `"x"`, `{"a":1} {"b":2}`, `{"a":1`, `{"a" "b"}`} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("Parse(%s) should have failed", in)
		}
	}
}

func TestStringAndKind(t *testing.T) {
	r, _ := Parse([]byte(`{"s":"a b","n":0,"f":1.5,"b":false,"z":null,"o":{"x":1}}`))
	cases := []struct {
		key  string
		want string
		ok   bool
		kind Kind
	}{
		{"s", "a b", true, KindString},
		{"n", "0", true, KindNumber},
		{"f", "1.5", true, KindNumber},
		{"b", "false", true, KindBool},
		{"z", "", false, KindNull},
		{"o", "", false, KindOther},
		{"absent", "", false, KindMissing},
	}
	for _, c := range cases {
		got, ok := r.String(c.key)
		if got != c.want || ok != c.ok {
			t.Errorf("String(%s) = %q,%v", c.key, got, ok)
		}
		if k := r.KindOf(c.key); k != c.kind {
			t.Errorf("KindOf(%s) = %v", c.key, k)
		}
	}
}

func TestSetDeleteClone(t *testing.T) {
	r := New()
	r.SetString("a", "1")
	r.SetString("b", "<html> & co")
	r.SetString("a", "2") // keeps position
	c := r.Clone()
	r.Delete("a")
	if b, _ := r.MarshalJSON(); string(b) != `{"b":"<html> & co"}` {
		t.Fatalf("after Delete: %s", b)
	}
	if b, _ := c.MarshalJSON(); string(b) != `{"a":"2","b":"<html> & co"}` {
		t.Fatalf("clone: %s", b)
	}
}

func TestDedupKey(t *testing.T) {
	if DedupKey("  Hello\t  WORLD \n") != "hello world" {
		t.Fatal(DedupKey("  Hello\t  WORLD \n"))
	}
	if DedupKey("Été") != DedupKey("été") {
		t.Fatal("unicode case folding")
	}
}

func TestParseValue(t *testing.T) {
	if string(ParseValue("1")) != `"1"` || string(ParseValue("json:1")) != `1` || string(ParseValue("json:{")) != `"json:{"` {
		t.Fatal("ParseValue")
	}
}

func TestReaderErrorsAndRecovery(t *testing.T) {
	in := "\uFEFF{\"a\":1}\n\n{bad\n{\"a\":2}\n"
	r := NewReader(strings.NewReader(in), "f")
	r.ReportEmpty = true
	var got []string
	for {
		rec, err := r.Next()
		if err == io.EOF {
			break
		}
		var le *LineError
		if errors.As(err, &le) {
			if errors.Is(err, ErrEmptyLine) {
				got = append(got, "empty@"+strconv.Itoa(le.Line))
			} else {
				got = append(got, "err@"+strconv.Itoa(le.Line))
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		v, _ := rec.String("a")
		got = append(got, v)
	}
	if strings.Join(got, " ") != "1 empty@2 err@3 2" {
		t.Fatalf("got %v", got)
	}
}

func TestCreateOutputRefusesInput(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.jsonl")
	if err := os.WriteFile(in, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateOutput(in, []string{in}); err == nil {
		t.Fatal("overwriting an input must be refused")
	}
	out, err := CreateOutput(filepath.Join(dir, "sub", "out.jsonl"), []string{in})
	if err != nil {
		t.Fatal(err)
	}
	out.Close()
}
