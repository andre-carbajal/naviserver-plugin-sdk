#!/usr/bin/env python3
"""Independent stdlib-only protocol fixture; never launches game processes.

Run with --manifest package/manifest.json. Handshake returns that manifest;
reconcile acknowledges context, extension.echo returns input, fixture.long emits
progress and accepts cancellation. stdout is reserved for framed JSON-RPC.
"""
import argparse
import json
from pathlib import Path
import sys
import threading

MAX_MESSAGE_BYTES = 16 * 1024 * 1024
MAX_HEADER_LINE_BYTES = 8192
MAX_HEADER_LINES = 32

write_lock = threading.Lock()
operation_lock = threading.Lock()
operations = {}


def send(message):
    body = json.dumps(message, separators=(",", ":")).encode("utf-8")
    if len(body) > MAX_MESSAGE_BYTES:
        raise ValueError("oversized message")
    with write_lock:
        sys.stdout.buffer.write(f"Content-Length: {len(body)}\r\n\r\n".encode("ascii") + body)
        sys.stdout.buffer.flush()


def _parse_header_line(raw_line, current_length):
    text = raw_line.decode("ascii").strip()
    if ":" not in text:
        raise ValueError("invalid frame header")
    key, value = text.split(":", 1)
    if key.lower() != "content-length":
        return current_length
    if current_length is not None:
        raise ValueError("duplicate content length")
    return int(value.strip())


def _read_header_length():
    length = None
    for _ in range(MAX_HEADER_LINES):
        line = sys.stdin.buffer.readline(MAX_HEADER_LINE_BYTES + 1)
        if not line:
            return None, False
        if len(line) > MAX_HEADER_LINE_BYTES or not line.endswith(b"\n"):
            raise ValueError("oversized header")
        if line in (b"\r\n", b"\n"):
            return length, True
        length = _parse_header_line(line, length)
    raise ValueError("unterminated frame header")


def read_message():
    length, terminated = _read_header_length()
    if not terminated:
        return None
    if length is None or not 0 <= length <= MAX_MESSAGE_BYTES:
        raise ValueError("invalid content length")
    body = sys.stdin.buffer.read(length)
    if len(body) != length:
        raise ValueError("truncated message")
    request = json.loads(body.decode("utf-8"))
    if not isinstance(request, dict) or request.get("jsonrpc") != "2.0" or not isinstance(request.get("method"), str):
        raise ValueError("unsupported protocol")
    return request


def _run_long_operation(params, canceled):
    if not isinstance(params, dict) or not params.get("operationId"):
        raise ValueError("operationId is required")
    op_id = params["operationId"]
    for percent in range(0, 101, 10):
        if canceled.wait(0.05):
            raise ValueError("operation canceled")
        send({
            "jsonrpc": "2.0",
            "method": "progress",
            "params": {
                "operationId": op_id,
                "percent": percent,
                "message": "fixture progress",
            },
        })


def _execute_method(method, params, manifest, canceled):
    if method == "handshake":
        return manifest
    if method == "reconcile":
        # Recover context only; never launch a game.
        return None
    if method == "extension.echo":
        return params
    if method == "fixture.long":
        _run_long_operation(params, canceled)
        return None
    raise ValueError("unsupported method")


def _extract_operation_id(params):
    if isinstance(params, dict):
        op_id = params.get("operationId")
        return op_id if isinstance(op_id, str) and op_id else None
    return None


def dispatch(request, manifest, canceled):
    method, params = request["method"], request.get("params")
    result, error = None, None
    try:
        result = _execute_method(method, params, manifest, canceled)
    except Exception as exc:
        error = {"code": -32000, "message": str(exc)}
    finally:
        operation_id = _extract_operation_id(params)
        if operation_id:
            with operation_lock:
                operations.pop(operation_id, None)
    if "id" in request:
        response = {"jsonrpc": "2.0", "id": request["id"]}
        if error is not None:
            response["error"] = error
        else:
            response["result"] = result
        send(response)


def _load_manifest(raw_path):
    if not raw_path or "\x00" in raw_path:
        raise ValueError("invalid manifest path")
    candidate = Path(raw_path)
    if ".." in candidate.parts:
        raise ValueError("manifest path traversal is not allowed")
    resolved = candidate.resolve(strict=True)
    if not candidate.is_absolute() and not resolved.is_relative_to(Path.cwd().resolve()):
        raise ValueError("relative manifest path escapes working directory")
    if not resolved.is_file() or resolved.suffix != ".json":
        raise ValueError("manifest path must point to a JSON file")
    with resolved.open(encoding="utf-8") as file:
        return json.load(file)


def _handle_request(request, manifest):
    method = request["method"]
    operation_id = _extract_operation_id(request.get("params"))
    with operation_lock:
        if method == "cancel":
            if operation_id in operations:
                operations[operation_id].set()
            return
        if operation_id and operation_id in operations:
            send({
                "jsonrpc": "2.0",
                "id": request.get("id"),
                "error": {"code": -32602, "message": "duplicate operation ID"},
            })
            return
        canceled = threading.Event()
        if operation_id:
            operations[operation_id] = canceled
    threading.Thread(
        target=dispatch,
        args=(request, manifest, canceled),
        daemon=True,
    ).start()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--manifest", required=True)
    args = parser.parse_args()
    try:
        manifest = _load_manifest(args.manifest)
        while (request := read_message()) is not None:
            _handle_request(request, manifest)
    except Exception as exc:
        print(f"protocol error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
