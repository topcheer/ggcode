package config

import (
	"reflect"
	"strings"
	"testing"
)

// probe_context configured the proactive context probe that v1.3.311 removes
// and was dropped from every config struct (D9-hygiene). The YAML loader is
// non-strict, so a leftover key in ggcode.yaml is simply ignored; this pin
// turns red the moment a field with that name comes back anywhere in the
// Config tree - under a yaml, json or js tag (the desktop settings model is
// generated from the json tags, so a json-only revival would reach users
// too) or as the Go field name itself. Fields the loader cannot see
// (yaml:"-") are skipped first: they are not config keys.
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
				if f.Tag.Get("yaml") == "-" {
					continue
				}
				for _, kind := range []string{"yaml", "json", "js"} {
					if strings.Split(f.Tag.Get(kind), ",")[0] == "probe_context" {
						return rt.Name() + "." + f.Name + " (" + kind + " tag)"
					}
				}
				if f.Name == "ProbeContext" {
					return rt.Name() + "." + f.Name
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
