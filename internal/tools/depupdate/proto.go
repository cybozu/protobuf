package main

import (
	"fmt"
	"strings"
)

// protoTokens splits a .proto file into tokens, dropping whitespace. A
// comment is one token whose text is its words, so that moving or
// re-indenting it does not change it.
func protoTokens(text string) ([]string, error) {
	var tokens []string
	isWord := func(c byte) bool {
		return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++
		case strings.HasPrefix(text[i:], "//"):
			end := strings.IndexByte(text[i:], '\n')
			if end < 0 {
				end = len(text) - i
			}
			tokens = append(tokens, "//"+strings.Join(strings.Fields(text[i+2:i+end]), " "))
			i += end
		case strings.HasPrefix(text[i:], "/*"):
			end := strings.Index(text[i+2:], "*/")
			if end < 0 {
				return nil, fmt.Errorf("unterminated comment at offset %d", i)
			}
			tokens = append(tokens, "/*"+strings.Join(strings.Fields(text[i+2:i+2+end]), " "))
			i += end + 4
		case c == '"' || c == '\'':
			j := i + 1
			for ; j < len(text) && text[j] != c; j++ {
				if text[j] == '\\' {
					j++
				} else if text[j] == '\n' {
					break
				}
			}
			if j >= len(text) || text[j] != c {
				return nil, fmt.Errorf("unterminated string at offset %d", i)
			}
			tokens = append(tokens, text[i:j+1])
			i = j + 1
		case isWord(c):
			j := i
			for j < len(text) && isWord(text[j]) {
				j++
			}
			tokens = append(tokens, text[i:j])
			i = j
		default:
			tokens = append(tokens, text[i:i+1])
			i++
		}
	}
	return tokens, nil
}

// formatOnly reports whether two .proto files differ only in whitespace and
// in the placement and indentation of comments, as a formatter changes
// them. The schema and the text of every comment stay the same.
func formatOnly(before, after string) error {
	b, err := protoTokens(before)
	if err != nil {
		return err
	}
	a, err := protoTokens(after)
	if err != nil {
		return err
	}
	for i := 0; i < len(b) && i < len(a); i++ {
		if b[i] != a[i] {
			return fmt.Errorf("token %d changed from %q to %q", i+1, b[i], a[i])
		}
	}
	if len(b) != len(a) {
		return fmt.Errorf("the number of tokens changed from %d to %d", len(b), len(a))
	}
	return nil
}
