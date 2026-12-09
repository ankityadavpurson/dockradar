package dotenv

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	t.Setenv("DR_TEST_HOME", "/home/x")
	p := filepath.Join(t.TempDir(), ".env")
	_ = os.WriteFile(p, []byte(`# comment
export A=1
B = two words # trailing comment
C='single ${DR_TEST_HOME} kept'
D="line\nbreak ${DR_TEST_HOME}"
E=${DR_TEST_HOME}/data
F=${MISSING:-fallback}
G="multi
line"
H=pa$$${word
bad line
`), 0o600)
	got, order, err := Parse(p, true)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "1", "B": "two words", "C": "single ${DR_TEST_HOME} kept",
		"D": "line\nbreak /home/x", "E": "/home/x/data", "F": "fallback", "G": "multi\nline", "H": "pa$$${word"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
	if len(order) != 8 || order[0] != "A" {
		t.Fatalf("order = %v", order)
	}
	lit, _, _ := Parse(p, false)
	if lit["E"] != "${DR_TEST_HOME}/data" {
		t.Fatalf("literal mode expanded: %q", lit["E"])
	}
}

func TestLoadKeepsEnvironment(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.env")
	_ = os.WriteFile(p, []byte("DR_TEST_KEEP=file\nDR_TEST_NEW=file\n"), 0o600)
	t.Setenv("DR_TEST_KEEP", "env")
	t.Setenv("DR_TEST_NEW", "")
	os.Unsetenv("DR_TEST_NEW")
	if err := Load(p, false); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("DR_TEST_KEEP") != "env" || os.Getenv("DR_TEST_NEW") != "file" {
		t.Fatalf("KEEP=%q NEW=%q", os.Getenv("DR_TEST_KEEP"), os.Getenv("DR_TEST_NEW"))
	}
}
