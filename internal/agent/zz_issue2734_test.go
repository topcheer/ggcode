package agent

import (
	"testing"
)

func TestIssue2734JsClassReMatchesInheritanceForms(t *testing.T) {
	cases := []string{
		"class Foo {",
		"class Foo extends Bar {",
		"class Foo extends Bar implements Baz {",
		"export default class Foo extends React.Component {",
		"export abstract class Foo extends Base {",
		"export class Foo extends Bar {",
		"class Foo extends NS.Base {",
		"class Foo<T> {",
	}
	for _, src := range cases {
		if !jsClassRe.MatchString(src) {
			t.Errorf("jsClassRe should match %q", src)
		}
		m := jsClassRe.FindStringSubmatch(src)
		if len(m) <= 1 || m[1] != "Foo" {
			t.Errorf("jsClassRe captured wrong name for %q: %v", src, m)
		}
	}
}

func TestIssue2734JsClassReStillExcludesNonClasses(t *testing.T) {
	nonClasses := []string{
		"  class Foo {",
		"const classy = {",
		"// class Foo extends Bar {",
		"let x = MyClass.class Foo",
	}
	for _, src := range nonClasses {
		if jsClassRe.MatchString(src) {
			t.Errorf("jsClassRe should NOT match %q", src)
		}
	}
}
