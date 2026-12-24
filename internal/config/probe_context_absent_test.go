package config

import (
	"reflect"
	"strings"
	"testing"
)

// probe_context configured the proactive context probe that v1.3.311 removes
// and was dropped from every config struct (D9-hygiene). The YAML loader is
// non-strict, so a leftover key in ggcode.yaml is simply ignored; this pin
// turns red the moment a field or yaml key with that name is added back
// anywhere in the Config tree.
func TestConfigHasNoProbeContextKey(t *testing.T) {
	var walk func(rt reflect.Type, seen map[reflect.Type]bool) string
	walk = func(rt reflect.Type, seen map[reflect.Type]bool) string {
		switch rt.Kind() {
		case reflect.Ptr, reflect.Slice, reflect.Array, reflect.Map:
			return walk(rt.Elem(), seen)
		case reflect.Interface:
			return ""
		case reflect.Struct:
			if seen[rt] {
				return ""
			}
			seen[rt] = true
			for i := 0; i < rt.NumField(); i++ {
				f := rt.Field(i)
				tag := strings.Split(f.Tag.Get("yaml"), ",")[0]
				if tag == "probe_context" || f.Name == "ProbeContext" {
					return rt.Name() + "." + f.Name
				}
				if f.Tag.Get("yaml") == "-" {
					continue
				}
				if hit := walk(f.Type, seen); hit != "" {
					return hit
				}
			}
		}
		return ""
	}
	if hit := walk(reflect.TypeOf(Config{}), map[reflect.Type]bool{}); hit != "" {
		t.Fatalf("probe_context is back at %s; the key was removed together with the context probe (v1.3.311) - a leftover ggcode.yaml line must stay ignored, not read", hit)
	}
}
