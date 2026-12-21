//go:build !(darwin && cgo)

package memreclaim

// nativeStats reports nothing on platforms without a hook: a zero field
// means "unknown", never "zero bytes".
func nativeStats() NativeMemory { return NativeMemory{} }
