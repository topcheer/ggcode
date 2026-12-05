package agent

const (
	commentedBlockThreshold = 3

	commentedMaxWarnings = 2
)

var commentCodeIndicators = []string{
	"return ",
	"return\t",
	"if ",
	"if(",
	"for ",
	"for(",
	"while ",
	"while(",
	"switch ",
	"switch(",
	"case ",
	"break;",
	"continue;",
	"throw ",
	"raise ",
	"panic(",
	"defer ",
	"go ",
	"await ",
	"await(",
	"yield ",
	"new ",
	"new(",
	"delete ",
	"sizeof(",
	"typedef ",
	"struct{",
	"struct {",
	"interface{",
	"interface {",
	"package ",
	"import ",
	"#include",
	"#import",
	"#define",
	"#pragma",
	"func ",
	"func(",
	"def ",
	"func ",
	"fn ",
	"pub fn ",
	"pubfn ",
	"void ",
	"int ",
	"const ",
	"let ",
	"let ",
	"var ",
	"val ",
	"mut ",
	"type ",
	"enum ",
	"union ",
	"class ",
	"public:",
	"private:",
	"protected:",
	"static ",
	"virtual ",
	"override ",
	"template<",
	"template <",
}

type commentSyntaxInfo struct {
	lineComment  string
	blockOpen    string
	blockClose   string
	hasBlockComm bool
}

var proseSignalWords = map[string]bool{
	"a": true, "an": true, "the": true, "and": true, "or": true,
	"but": true, "is": true, "are": true, "was": true, "were": true,
	"be": true, "been": true, "of": true, "to": true, "in": true,
	"on": true, "at": true, "by": true, "with": true, "from": true,
	"as": true, "into": true, "than": true, "then": true, "this": true,
	"that": true, "these": true, "those": true, "it": true, "its": true,
	"we": true, "our": true, "you": true, "your": true, "they": true,
	"their": true, "not": true, "no": true, "do": true, "does": true,
	"did": true, "have": true, "has": true, "had": true, "will": true,
	"would": true, "can": true, "could": true, "should": true, "may": true,
	"might": true, "must": true, "when": true, "where": true, "which": true,
	"who": true, "whose": true, "why": true, "how": true, "what": true,
	"also": true, "only": true, "just": true, "any": true, "all": true,
	"some": true, "such": true, "both": true, "each": true, "other": true,
	"more": true, "most": true, "many": true, "see": true, "above": true,
	"below": true, "use": true, "used": true, "using": true, "via": true,
	"per": true, "over": true, "under": true, "once": true, "here": true,
	"there": true, "again": true, "further": true,
}
