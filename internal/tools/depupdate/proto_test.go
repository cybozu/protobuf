package main

import (
	"strings"
	"testing"
)

const testProto = `syntax = "proto3";

package cybozu.example;

// Options of a field.
message Rule {
  /* The maximum
   * length. */
  uint32 max_len = 1 [(foo.bar) = "a//b", json_name="maxLen"]; // trailing
  repeated string s = 2 [default = 'it\'s'];
}
`

func TestFormatOnly(t *testing.T) {
	formatted := `syntax = "proto3";
package cybozu.example;
// Options of a field.
message Rule {
    /* The maximum
       * length. */
    uint32 max_len = 1 [
        (foo.bar) = "a//b",
        json_name = "maxLen"
    ];
    // trailing
    repeated string s = 2 [default = 'it\'s'];
}
`
	if err := formatOnly(testProto, formatted); err != nil {
		t.Errorf("a formatting change was rejected: %v", err)
	}
	rejected := map[string]string{
		"field number":  `uint32 max_len = 1`,
		"string":        `"a//b"`,
		"comment text":  `// trailing`,
		"block comment": `The maximum`,
		"joined words":  `repeated string`,
	}
	replacements := map[string]string{
		"field number":  `uint32 max_len = 3`,
		"string":        `"a// b"`,
		"comment text":  `// trailing!`,
		"block comment": `The minimum`,
		"joined words":  `repeatedstring`,
	}
	for name, old := range rejected {
		changed := replaceOnce(t, testProto, old, replacements[name])
		if err := formatOnly(testProto, changed); err == nil {
			t.Errorf("%s: not rejected", name)
		}
	}
	for _, bad := range []string{`message "x`, "/* x", `"a\"`} {
		if _, err := protoTokens(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func replaceOnce(t *testing.T, s, old, new string) string {
	t.Helper()
	if strings.Count(s, old) != 1 {
		t.Fatalf("%q must occur once", old)
	}
	return strings.Replace(s, old, new, 1)
}
