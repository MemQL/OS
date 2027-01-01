# Runs one command in a workbench, and says on its own output how that ended. It gets one
# line of JSON (run, seconds, passed, failed) and after it the files, as a tar in gzip.
import collections, io, json, os, selectors, signal, subprocess, sys, tarfile, time

ask = json.loads(sys.stdin.buffer.readline())
packed = sys.stdin.buffer.read()
signal.alarm(int(ask["seconds"]) + 20)  # whatever happens below, the workbench goes


def end(state, code, seconds, output, dropped):
    limit = ask["passed"] if state == "passed" else ask["failed"]
    text = output.decode("utf-8", "replace").encode()
    cut = dropped or len(text) > limit
    text = text[-limit:].decode("utf-8", "ignore")
    print(json.dumps({"state": state, "exit": code, "seconds": round(seconds, 3), "output": text, "cut": cut}))
    sys.stdout.flush()
    os._exit(0)


if packed:
    try:
        with tarfile.open(fileobj=io.BytesIO(packed), mode="r:gz") as files:
            files.extractall("/workspace", filter="data")
    except (tarfile.TarError, OSError, EOFError) as why:
        end("failed", 125, 0, ("The files could not be unpacked into the 256 MiB of the workbench: %s\n" % why).encode(), False)
    del packed


def first_to_go():
    # When the memory is full, this command ends, and not what tells of it.
    with open("/proc/self/oom_score_adj", "w") as score:
        score.write("1000")


begin = time.monotonic()
try:
    command = subprocess.Popen(ask["run"], cwd="/workspace", stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                               stderr=subprocess.STDOUT, start_new_session=True, preexec_fn=first_to_go)
except (OSError, ValueError, subprocess.SubprocessError) as why:
    end("failed", 127, 0, ("The command could not start: %s\n" % why).encode(), False)

kept, held, dropped = collections.deque(), 0, False
os.set_blocking(command.stdout.fileno(), False)
wait = selectors.DefaultSelector()
wait.register(command.stdout, selectors.EVENT_READ)


def read():
    global held, dropped
    chunk = command.stdout.read(65536)
    if not chunk:
        return chunk is None  # nothing now, or nothing ever again
    kept.append(chunk)
    held += len(chunk)
    while held - len(kept[0]) >= ask["failed"]:
        held -= len(kept.popleft())
        dropped = True
    return True


open_, late = True, False
while command.poll() is None:
    left = begin + ask["seconds"] - time.monotonic()
    if left <= 0:
        late = True
        break
    if open_ and wait.select(min(left, 0.2)):
        open_ = read()
        if not open_:
            wait.unregister(command.stdout)
    elif not open_:
        time.sleep(min(left, 0.05))
took = time.monotonic() - begin
try:
    os.killpg(command.pid, signal.SIGKILL)
except ProcessLookupError:
    pass
command.wait()
for _ in range(64):  # what was still on its way, and not what somebody goes on writing
    before = held, dropped
    if not open_ or not read() or (held, dropped) == before:
        break
if late:
    end("timed_out", 0, took, b"".join(kept), dropped)
code = command.returncode
end("passed" if code == 0 else "failed", code, took, b"".join(kept), dropped)
