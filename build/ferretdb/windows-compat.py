"""Overlay Go and SQLite dependencies without changing shared toolchains or modules."""
import json
from pathlib import Path
import os
import shutil
import struct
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
    # syscall and internal/syscall/windows both contain zsyscall_windows.go.
    target = out / f"{len(files)}-{source.name}"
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

# XP has Std/Dlt time zone names but no RegLoadMUIStringW. Returning
# ErrNotExist lets time.matchZoneKey take its normal registry fallback.
overlay("../internal/syscall/windows/registry/value.go", [
    ('func (k Key) GetMUIStringValue(name string) (string, error) {',
     """func (k Key) GetMUIStringValue(name string) (string, error) {
	if procRegLoadMUIStringW.Find() != nil {
		return "", ErrNotExist
	}"""),
])

overlay("../net/sock_windows.go", [
    ('s, err := wsaSocketFunc(int32(family), int32(sotype), int32(proto),',
     """var s syscall.Handle
	var err error
	major, _, _ := windows.Version()
	if major >= 6 {
		s, err = wsaSocketFunc(int32(family), int32(sotype), int32(proto),"""),
    ('if err != nil {', """}
	if major < 6 || err == windows.WSAEINVAL || err == syscall.Errno(10045) {
		// XP does not support WSA_FLAG_NO_HANDLE_INHERIT. Avoid requesting
		// it even if the provider reports a different error for unknown flags.
		syscall.ForkLock.RLock()
		defer syscall.ForkLock.RUnlock()
		s, err = wsaSocketFunc(int32(family), int32(sotype), int32(proto),
			nil, 0, windows.WSA_FLAG_OVERLAPPED)
		if err == nil {
			if err = syscall.SetHandleInformation(s, syscall.HANDLE_FLAG_INHERIT, 0); err != nil {
				syscall.Closesocket(s)
			}
		}
	}
	if err != nil {"""),
])

# On XP CancelIo cancels only operations started by this OS thread. Keep
# the submitting goroutine on that thread until completion or cancellation.
overlay("../internal/poll/fd_windows.go", [
    ('// execIO executes a single IO operation o.', '''var legacyCancel = sync.OnceValue(func() bool { return syscall.LoadCancelIoEx() != nil })

// execIO executes a single IO operation o.'''),
    ('qty, err := submit(o)', """if legacyCancel() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
	}
	qty, err := submit(o)"""),
])

overlay("../syscall/zsyscall_windows.go", [
    ('func CancelIoEx(s Handle, o *Overlapped) (err error) {', """func CancelIoEx(s Handle, o *Overlapped) (err error) {
	if procCancelIoEx.Find() != nil {
		return CancelIo(s)
	}"""),
    ('func SetFileCompletionNotificationModes(handle Handle, flags uint8) (err error) {',
     """func SetFileCompletionNotificationModes(handle Handle, flags uint8) (err error) {
	if procSetFileCompletionNotificationModes.Find() != nil {
		return Errno(50) // poll keeps waitOnSuccess enabled
	}"""),
    ('r0, _, e1 := SyscallN(procGetFinalPathNameByHandleW.Addr()', """if procGetFinalPathNameByHandleW.Find() != nil {
		return 0, Errno(50)
	}
	r0, _, e1 := SyscallN(procGetFinalPathNameByHandleW.Addr()"""),
])

overlay("../syscall/syscall_windows.go", [
    ('func Ftruncate(fd Handle, length int64) (err error) {', """func Ftruncate(fd Handle, length int64) (err error) {
	if procSetFileInformationByHandle.Find() != nil {
		pos, err := Seek(fd, 0, 1)
		if err != nil { return err }
		if _, err = Seek(fd, length, 0); err != nil { return err }
		err = SetEndOfFile(fd)
		_, restore := Seek(fd, pos, 0)
		if err != nil { return err }
		return restore
	}"""),
])

overlay("../internal/syscall/windows/zsyscall_windows.go", [
    ('r1, _, e1 := syscall.SyscallN(procGetVolumeInformationByHandleW.Addr()', """if procGetVolumeInformationByHandleW.Find() != nil {
		return syscall.Errno(50)
	}
	r1, _, e1 := syscall.SyscallN(procGetVolumeInformationByHandleW.Addr()"""),
    ('r0, _, e1 := syscall.SyscallN(procGetFinalPathNameByHandleW.Addr()', """if procGetFinalPathNameByHandleW.Find() != nil {
		return 0, syscall.Errno(50)
	}
	r0, _, e1 := syscall.SyscallN(procGetFinalPathNameByHandleW.Addr()"""),
    ('r0, _, e1 := syscall.SyscallN(procReOpenFile.Addr()', """if procReOpenFile.Find() != nil {
		return syscall.InvalidHandle, syscall.Errno(50)
	}
	r0, _, e1 := syscall.SyscallN(procReOpenFile.Addr()"""),
    ('r1, _, e1 := syscall.SyscallN(procSetFileInformationByHandle.Addr()', """if procSetFileInformationByHandle.Find() != nil {
		if fileInformationClass != FileBasicInfo { return syscall.Errno(50) }
		// Native FileBasicInformation.
		return NtSetInformationFile(handle, &IO_STATUS_BLOCK{}, buf, bufsize, 4)
	}
	r1, _, e1 := syscall.SyscallN(procSetFileInformationByHandle.Addr()"""),
    ('func GetFileInformationByHandleEx(handle', """var queryDirectory = modntdll.NewProc("NtQueryDirectoryFile")

func GetFileInformationByHandleEx(handle"""),
    ('r1, _, e1 := syscall.SyscallN(procGetFileInformationByHandleEx.Addr()', """if procGetFileInformationByHandleEx.Find() != nil {
		// os.ReadDir uses FILE_FULL_DIR_INFO when volume capabilities
		// are unknown. Native FileFullDirectoryInformation has the same layout.
		var restart uintptr
		switch class {
		case FileFullDirectoryRestartInfo:
			restart = 1
		case FileFullDirectoryInfo:
		default:
			return syscall.Errno(50)
		}
		var status IO_STATUS_BLOCK
		rc, _, _ := queryDirectory.Call(uintptr(handle), 0, 0, 0, uintptr(unsafe.Pointer(&status)),
			uintptr(unsafe.Pointer(info)), uintptr(bufsize), 2, 0, 0, restart)
		if rc == 0x103 { // STATUS_PENDING
			if _, err := syscall.WaitForSingleObject(handle, syscall.INFINITE); err != nil { return err }
			rc = uintptr(status.Status)
		}
		if rc != 0 { return NTStatus(rc).Errno() }
		return nil
	}
	r1, _, e1 := syscall.SyscallN(procGetFileInformationByHandleEx.Addr()"""),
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

# SQLite calls the dynamically loaded GetTickCount64 while opening a
# database, even before a client connects. A static PE import check cannot
# see it. Use the same version selected by go.mod, outside GOMODCACHE so
# Go accepts the overlay. Keep the checkout and downloaded module intact.
go = root / "bin" / ("go.exe" if os.name == "nt" else "go")
modfile = out / "windows.mod"
shutil.copyfile("go.mod", modfile)
shutil.copyfile("go.sum", modfile.with_suffix(".sum"))
libc = json.loads(subprocess.check_output(
    [str(go), "mod", "download", f"-modfile={modfile}", "-json", "modernc.org/libc"], env=env))
libdir = out / "libc"
libdir.symlink_to(libc["Dir"], target_is_directory=True)
# Avoid embedding the checkout's absolute path in Go build information.
replacement = os.path.relpath(libdir) if out.drive == Path.cwd().drive else str(libdir)
if not os.path.isabs(replacement):
    replacement = "./" + Path(replacement).as_posix()
subprocess.run([str(go), "mod", "edit", f"-modfile={modfile}",
                f"-replace=modernc.org/libc={replacement}"], env=env, check=True)
arch = env["GOARCH"]
overlay(libdir / f"libc_windows_{arch}.go", [
    ("func XGetTickCount64(t *TLS) uint64 {", """func XGetTickCount64(t *TLS) uint64 {
	if procGetTickCount64.Find() != nil {
		// XP provides a DWORD tick count. SQLite mixes it into its seed.
		return uint64(XGetTickCount(t))
	}"""),
])

(out / "overlay.json").write_text(json.dumps({"Replace": files}))


def set_windows_version(binary, arch):
    # Go's linker emits 10.0 even for a build using the legacy runtime.
    # Only adjust the two version pairs in our own unsigned Go executable.
    machine, magic, minor = {"386": (0x14c, 0x10b, 1), "amd64": (0x8664, 0x20b, 2)}[arch]
    with binary.open("r+b") as f:
        f.seek(60)
        pe = struct.unpack("<I", f.read(4))[0]
        f.seek(pe)
        header = f.read(24 + 160)
        cert = 24 + (96 if arch == "386" else 112) + 4 * 8
        if (len(header) != 184 or header[:4] != b"PE\0\0" or struct.unpack_from("<H", header, 4)[0] != machine
                or struct.unpack_from("<H", header, 24)[0] != magic
                or any(header[cert:cert + 8]) or any(header[88:92])):
            raise ValueError(f"Expected unsigned Go Windows {arch} executable")
        for offset in (40, 48):
            f.seek(pe + 24 + offset)
            f.write(struct.pack("<HH", 5, minor))


with scratch:
    args = sys.argv[1:]
    binary = Path(args[args.index("-o") + 1])
    subprocess.run([str(go), "build", f"-modfile={modfile}", f"-overlay={out / 'overlay.json'}", *args], env=env, check=True)
    set_windows_version(binary, os.environ["GOARCH"])
