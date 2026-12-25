package config

import (
	"reflect"
	"strings"
	"testing"
)

// probe_context configured the proactive context probe that v1.3.311 removes
// and was dropped from every config struct (D9-hygiene). The YAML loader is
// non-strict, so a leftover key in ggcode.yaml is simply ignored; this pin
// turns red the moment the key comes back anywhere in the Config tree, on
// either surface:
//   - serialization: a json or js tag named probe_context, on ANY field -
//     the Config tree is JSON-serialized for the desktop (json tags), so a
//     json-only revival would reach users even where the YAML loader cannot
//     see the field (yaml:"-");
//   - loading: a yaml tag named probe_context, or the Go field name itself,
//     on a field the loader can see. A yaml:"-" field named ProbeContext is
//     not a config key and passes.
//
// Both surfaces are policed; the yaml:"-" skip applies to the loading check
// only.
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
				// Serialization surface: every field, regardless of its
				// yaml tag.
				for _, kind := range []string{"json", "js"} {
					if strings.Split(f.Tag.Get(kind), ",")[0] == "probe_context" {
						return rt.Name() + "." + f.Name + " (" + kind + " tag)"
					}
				}
				// Loading surface: only fields the YAML loader can see.
				if f.Tag.Get("yaml") == "-" {
					continue
				}
				if strings.Split(f.Tag.Get("yaml"), ",")[0] == "probe_context" || f.Name == "ProbeContext" {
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
