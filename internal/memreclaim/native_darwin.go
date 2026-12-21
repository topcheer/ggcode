//go:build darwin && cgo

package memreclaim

/*
#include <malloc/malloc.h>
#include <mach/mach.h>
#include <stdint.h>

static void gg_malloc_stats(uint64_t *bytes, uint64_t *nodes) {
	malloc_statistics_t s;
	malloc_zone_statistics(NULL, &s);
	*bytes = (uint64_t)s.size_in_use;
	*nodes = (uint64_t)s.blocks_in_use;
}

// gg_phys_footprint returns the same number Activity Monitor's "Memory"
// column shows: resident dirty pages plus compressed pages.
static uint64_t gg_phys_footprint(void) {
	struct task_vm_info info;
	mach_msg_type_number_t count = TASK_VM_INFO_COUNT;
	if (task_info(mach_task_self(), TASK_VM_INFO, (task_info_t)&info, &count) != KERN_SUCCESS) {
		return 0;
	}
	return (uint64_t)info.phys_footprint;
}
*/
import "C"

func nativeStats() NativeMemory {
	var mallocBytes, mallocNodes uint64
	C.gg_malloc_stats((*C.uint64_t)(&mallocBytes), (*C.uint64_t)(&mallocNodes))
	return NativeMemory{
		MallocBytes:    mallocBytes,
		MallocNodes:    mallocNodes,
		FootprintBytes: uint64(C.gg_phys_footprint()),
	}
}
