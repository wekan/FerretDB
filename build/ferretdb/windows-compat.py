"""Generate a per-build Go runtime overlay without modifying GOROOT."""
import json
from pathlib import Path
import os
import subprocess
import sys
import tempfile

# Use the version selected by go.mod, including downloaded toolchains.
env = os.environ.copy()
config = json.loads(subprocess.check_output(["go", "env", "-json", "GOROOT", "GOMODCACHE"]))
root = Path(config["GOROOT"])
scratch = tempfile.TemporaryDirectory(prefix="windows-compat-")
out = Path(scratch.name).resolve()
if Path(config["GOMODCACHE"]) in root.parents:
    # Go rejects overlay paths under the module cache.
    (out / "go").symlink_to(root, target_is_directory=True)
    root = out / "go"
    env.update(GOROOT=str(root), GOTOOLCHAIN="local")
runtime = root / "src/runtime"
files = {}


def overlay(name, replacements):
    source = Path(os.path.normpath(runtime / name))
    text = source.read_text()
    for old, new in replacements:
        if text.count(old) != 1:
            raise SystemExit(f"Review Windows runtime overlay for changed Go source in {name}: {old}")
        text = text.replace(old, new)
    target = out / source.name
    target.write_text(text)
    files[str(source)] = str(target)


# Keep the loader import table usable without the post-XP exports.
optional = {
    "GetQueuedCompletionStatusEx": 6, "CreateWaitableTimerExW": 4,
    "AddVectoredContinueHandler": 2, "RaiseFailFastException": 3,
    "GetErrorMode": 0, "WerGetFlags": 2, "WerSetFlags": 1,
}
imports = []
for name, nargs in optional.items():
    imports.extend([
        (f'//go:cgo_import_dynamic runtime._{name} {name}%{nargs} "kernel32.dll"\n', ''),
        (f'\t_{name},\n', ''),
    ])
declarations = "".join(f'var _{name} stdFunction\n' for name in optional)
resolve = "".join(f'\t_{name} = windowsFindfunc(k32, []byte("{name}\\000"))\n' for name in optional)

overlay("os_windows.go", imports + [
    ('//go:cgo_import_dynamic runtime._GetProcAddress', """//go:cgo_import_dynamic runtime._GetModuleHandleW GetModuleHandleW%1 "kernel32.dll"
//go:cgo_import_dynamic runtime._GetQueuedCompletionStatus GetQueuedCompletionStatus%5 "kernel32.dll"
//go:cgo_import_dynamic runtime._GetProcAddress"""),
    ('\t_GetProcAddress,', '\t_GetModuleHandleW,\n\t_GetQueuedCompletionStatus,\n\t_GetProcAddress,'),
    ('func loadOptionalSyscalls() {', declarations + """
func loadOptionalSyscalls() {
	kernel := [...]uint16{'k', 'e', 'r', 'n', 'e', 'l', '3', '2', '.', 'd', 'l', 'l', 0}
	k32 := stdcall(_GetModuleHandleW, uintptr(unsafe.Pointer(&kernel[0])))
	if k32 == 0 {
		throw("kernel32.dll not found")
	}
""" + resolve),
    ('//go:cgo_import_dynamic runtime._GetSystemDirectoryA',
     """//go:cgo_import_dynamic runtime._GetSystemDirectoryW GetSystemDirectoryW%2 "kernel32.dll"
//go:cgo_import_dynamic runtime._GetSystemDirectoryA"""),
    ('\t_GetSystemDirectoryA,', '\t_GetSystemDirectoryW,\n\t_GetSystemDirectoryA,'),
    ('return stdcall(_LoadLibraryExW, uintptr(unsafe.Pointer(&name[0])), 0, _LOAD_LIBRARY_SEARCH_SYSTEM32)',
     r"""h := stdcall(_LoadLibraryExW, uintptr(unsafe.Pointer(&name[0])), 0, _LOAD_LIBRARY_SEARCH_SYSTEM32)
	if h != 0 || getlasterror() != 87 { // ERROR_INVALID_PARAMETER
		return h
	}
	// Older loaders need an absolute path. All names here are runtime constants.
	var path [_MAX_PATH+1]uint16
	n := stdcall(_GetSystemDirectoryW, uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
	if n == 0 || n >= uintptr(len(path)) || int(n)+1+len(name) > len(path) {
		return 0
	}
	path[n] = '\\'
	copy(path[n+1:], name)
	return stdcall(_LoadLibraryExW, uintptr(unsafe.Pointer(&path[0])), 0, 0)"""),
    (r"""	if bcryptPrimitives == 0 {
		throw("bcryptprimitives.dll not found")
	}
	_ProcessPrng = windowsFindfunc(bcryptPrimitives, []byte("ProcessPrng\000"))""",
     r"""	if bcryptPrimitives != 0 {
		_ProcessPrng = windowsFindfunc(bcryptPrimitives, []byte("ProcessPrng\000"))
	}
	if _ProcessPrng == nil {
		// The runtime reads a small seed. Both APIs return BOOLEAN.
		advapi := [...]uint16{'a','d','v','a','p','i','3','2','.','d','l','l',0}
		if lib := windowsLoadSystemLib(advapi[:]); lib != 0 {
			_ProcessPrng = windowsFindfunc(lib, []byte("SystemFunction036\000"))
		}
		if _ProcessPrng == nil {
			throw("Windows random provider unavailable")
		}
	}"""),
    ('func createHighResTimer() uintptr {', """func createHighResTimer() uintptr {
	if _CreateWaitableTimerExW == nil {
		return 0 // Use the existing winmm timer path.
	}"""),
])

overlay("signal_windows.go", [
    ('func preventErrorDialogs() {\n\terrormode := stdcall(_GetErrorMode)', """func preventErrorDialogs() {
	var errormode uintptr
	if _GetErrorMode != nil {
		errormode = stdcall(_GetErrorMode)
	} else {
		// SetErrorMode returns the previous process mode.
		errormode = stdcall(_SetErrorMode, windows.SEM_FAILCRITICALERRORS)
	}"""),
    ('\tvar werflags uintptr', """	if _WerGetFlags == nil || _WerSetFlags == nil {
		return
	}
	var werflags uintptr"""),
    ('func enableWER() {', """func enableWER() {
	if _GetErrorMode == nil || _WerSetFlags == nil {
		return
	}"""),
    ('if GOARCH == "386" {\n\t\t// use SetUnhandledExceptionFilter for windows-386.',
     'if GOARCH == "386" || _AddVectoredContinueHandler == nil {'),
    ('\tstdcall(_RaiseFailFastException,', """	if _RaiseFailFastException == nil {
		exit(int32(info.ExceptionCode))
		return
	}
	stdcall(_RaiseFailFastException,"""),
])

overlay("netpoll_windows.go", [
    ('if stdcall(_GetQueuedCompletionStatusEx, iocphandle, uintptr(unsafe.Pointer(&entries[0])), uintptr(n), uintptr(unsafe.Pointer(&n)), uintptr(wait), 0) == 0 {',
     '''var ok uintptr
	if _GetQueuedCompletionStatusEx != nil {
		ok = stdcall(_GetQueuedCompletionStatusEx, iocphandle, uintptr(unsafe.Pointer(&entries[0])), uintptr(n), uintptr(unsafe.Pointer(&n)), uintptr(wait), 0)
	} else {
		// XP dequeues one packet. A failed operation also delivers a packet.
		e := &entries[0]
		n = 1
		ok = stdcall(_GetQueuedCompletionStatus, iocphandle, uintptr(unsafe.Pointer(&e.qty)), uintptr(unsafe.Pointer(&e.key)), uintptr(unsafe.Pointer(&e.ov)), uintptr(wait))
		if e.ov != nil {
			ok = 1
		}
	}
	if ok == 0 {'''),
    ('GetQueuedCompletionStatusEx failed', 'completion port wait failed'),
])

overlay("../syscall/dll_windows.go", [
    ('//go:cgo_import_dynamic syscall.__LoadLibraryExW',
     """//go:cgo_import_dynamic syscall.__GetSystemDirectoryW GetSystemDirectoryW%2 "kernel32.dll"
//go:cgo_import_dynamic syscall.__LoadLibraryExW"""),
    ('\t__LoadLibraryExW unsafe.Pointer', '\t__GetSystemDirectoryW unsafe.Pointer\n\t__LoadLibraryExW unsafe.Pointer'),
    ('0, _LOAD_LIBRARY_SEARCH_SYSTEM32)', r"""0, _LOAD_LIBRARY_SEARCH_SYSTEM32)
	if handle == 0 && err == _ERROR_INVALID_PARAMETER {
		name := utf16PtrToString(filename)
		if name == "" || name == "." || name == ".." {
			return 0, err
		}
		for _, c := range name {
			if c == '\\' || c == '/' || c == ':' {
				return 0, err
			}
		}
		var dir [261]uint16
		n, _, _ := SyscallN(uintptr(__GetSystemDirectoryW), uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
		if n == 0 || n >= uintptr(len(dir)) {
			return 0, err
		}
		return loadlibrary(StringToUTF16Ptr(UTF16ToString(dir[:n]) + "\\" + name))
	}"""),
])

overlay("../internal/syscall/windows/zsyscall_windows.go", [
    ('func ProcessPrng(buf []byte) (err error) {', """var procRtlGenRandom = modadvapi32.NewProc("SystemFunction036")

func ProcessPrng(buf []byte) (err error) {
	if procProcessPrng.Find() != nil {
		if err := procRtlGenRandom.Find(); err != nil {
			return err
		}
		// RtlGenRandom takes ULONG even on 64-bit Windows.
		for len(buf) != 0 {
			n := min(len(buf), 1<<30)
			ok, _, _ := procRtlGenRandom.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(n))
			if ok&0xff == 0 {
				return syscall.EIO
			}
			buf = buf[n:]
		}
		return nil
	}"""),
])

(out / "overlay.json").write_text(json.dumps({"Replace": files}))

go = root / "bin" / ("go.exe" if os.name == "nt" else "go")
with scratch:
    sys.exit(subprocess.call([str(go), "build", f"-overlay={out / 'overlay.json'}", *sys.argv[1:]], env=env))
