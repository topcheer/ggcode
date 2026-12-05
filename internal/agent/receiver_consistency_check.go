package agent

var receiverAntiPatternNames = map[string]bool{
	"this": true,
	"self": true,
}

type receiverInstance struct {
	typeName string
	varName  string
	posStr   string
}

type inconsistentReceiverGroup struct {
	typeName string
	names    map[string][]receiverInstance
}
