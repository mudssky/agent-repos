package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var fmtVerbRe = regexp.MustCompile(`%(?:%|[\d.\-+#* ]*[vTtbcdoOqxXUeEfFgGsp])`)

func formatVerbs(s string) []string {
	matches := fmtVerbRe.FindAllString(s, -1)
	verbs := make([]string, 0, len(matches))
	for _, m := range matches {
		if m == "%%" {
			continue
		}
		verbs = append(verbs, m)
	}
	return verbs
}

func TestLocalesKeyAndFormatParity(t *testing.T) {
	en := Locales["en"].Messages
	zh := Locales["zh-CN"].Messages

	for key, enVal := range en {
		zhVal, ok := zh[key]
		if !ok {
			t.Errorf("zh-CN locale missing message key %q", key)
			continue
		}
		enVerbs := formatVerbs(enVal)
		zhVerbs := formatVerbs(zhVal)
		if len(enVerbs) != len(zhVerbs) {
			t.Errorf("message %q format verb count mismatch: en=%v zh-CN=%v", key, enVerbs, zhVerbs)
		}
	}
	for key := range zh {
		if _, ok := en[key]; !ok {
			t.Errorf("en locale missing message key %q", key)
		}
	}
}

func TestTfCallArgCountsMatchLocaleVerbs(t *testing.T) {
	fset := token.NewFileSet()

	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Tf" || len(call.Args) == 0 {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			key, unquoteErr := strconv.Unquote(lit.Value)
			if unquoteErr != nil {
				return true
			}
			argc := len(call.Args) - 1
			pos := fset.Position(call.Pos())
			for _, lang := range []Language{"en", "zh-CN"} {
				tmpl, exists := Locales[lang].Messages[key]
				if !exists {
					t.Errorf("%s:%d: Tf(%q) references missing key in %s", pos.Filename, pos.Line, key, lang)
					continue
				}
				verbs := formatVerbs(tmpl)
				if len(verbs) != argc {
					t.Errorf("%s:%d: Tf(%q) passes %d arg(s), but %s template has %d verb(s): %q",
						pos.Filename, pos.Line, key, argc, lang, len(verbs), tmpl)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal package: %v", err)
	}
}
