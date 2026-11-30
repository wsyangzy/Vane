//go:build windows

package monitor

import (
	"os"
	"runtime"
	"testing"

	"golang.org/x/sys/windows"
)

func TestProcessMemoryIncludesNativeAllocationsOutsideGoHeap(t *testing.T) {
	runtime.GC()
	before, err := CurrentProcessMemory()
	if err != nil {
		t.Fatal(err)
	}
	var goBefore, goAfter runtime.MemStats
	runtime.ReadMemStats(&goBefore)
	const size = 16 << 20
	address, err := windows.VirtualAlloc(0, size, windows.MEM_RESERVE|windows.MEM_COMMIT, windows.PAGE_READWRITE)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := windows.VirtualFree(address, 0, windows.MEM_RELEASE); err != nil {
			t.Error(err)
		}
	})
	// Touch each page so the allocation contributes to the working set.
	process := windows.CurrentProcess()
	value := byte(1)
	pageSize := uintptr(os.Getpagesize())
	for offset := uintptr(0); offset < size; offset += pageSize {
		if err := windows.WriteProcessMemory(process, address+offset, &value, 1, nil); err != nil {
			t.Fatalf("touch native page at offset %d: %v", offset, err)
		}
	}
	after, err := CurrentProcessMemory()
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&goAfter)
	if !after.PrivateAvailable || after.PrivateBytes < before.PrivateBytes+size/2 || after.WorkingSetBytes < before.WorkingSetBytes+size/2 {
		t.Fatalf("native allocation missing: before=%+v after=%+v", before, after)
	}
	if goAfter.Alloc > goBefore.Alloc+size/4 {
		t.Fatal("fixture allocated its payload on the Go heap")
	}
}
