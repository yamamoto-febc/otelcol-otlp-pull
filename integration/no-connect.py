"""Build a test-only source Collector with Go net dialing disabled."""
import json
import os
from pathlib import Path
import subprocess
import tempfile


def run(*args, **kwargs):
    subprocess.run(args, check=True, **kwargs)


def main():
    root = Path(__file__).resolve().parents[1]
    build = root / "build"
    original = Path(subprocess.check_output(["go", "env", "GOROOT"], text=True).strip()) / "src/net/fd_unix.go"
    code = original.read_text()
    marker = "switch err := connectFunc(fd.pfd.Sysfd, ra); err {"
    if code.count(marker) != 1:
        raise SystemExit("unsupported Go net implementation")

    with tempfile.TemporaryDirectory() as tmp:
        overlay = Path(tmp) / "overlay.json"
        replacement = Path(tmp) / "fd_unix.go"
        replacement.write_text(code.replace(marker, "return nil, syscall.EPERM\n" + marker))
        overlay.write_text(json.dumps({"Replace": {str(original): str(replacement)}}))
        probe = Path(tmp) / "probe.go"
        probe.write_text("""package main
import ("errors"; "net"; "syscall")
func main() {
    l, err := net.Listen("tcp", "127.0.0.1:0")
    if err != nil { panic(err) }
    defer l.Close()
    c, err := net.Dial("tcp", l.Addr().String())
    if c != nil { c.Close() }
    if !errors.Is(err, syscall.EPERM) { panic("outbound dial was not blocked") }
}
""")
        flag = "-overlay=" + str(overlay)
        run("go", "run", flag, str(probe), cwd=root)
        print("Control: Go TCP dial denied with EPERM", flush=True)
        guarded = Path(tmp) / "source"
        run("go", "build", flag, "-o", str(guarded), ".", cwd=build)
        env = dict(os.environ, OTLP_PULL_COLLECTOR=str(build / "otlp-pull-collector"),
                   OTLP_PULL_SOURCE_BINARY=str(guarded))
        # The standard Push control requires a working outbound connection.
        run("go", "test", "-v", "-count=1", "-tags=integration", "-skip", "^TestStorageAtCapacity$/^push$",
            "./integration", cwd=root, env=env)


if __name__ == "__main__":
    main()
