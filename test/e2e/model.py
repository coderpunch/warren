# The stub model server of the end-to-end test (specification 01, section 4.3).
# It has the OpenAI routes GET /v1/models and POST /v1/chat/completions on
# port 8080, with the models e2e and e2e-private. It uses only the standard
# library of Python. run.sh puts this file into the ConfigMap e2e-model.
#
# Rules for a chat completion request:
# 1. The last message is a user message, and its text is a JSON object with
#    the key "tool": the reply is one call of that tool, with the value of
#    "arguments". If the tool list of the request does not have that name,
#    the reply is the text e2e-no-such-tool.
# 2. The last message is a user message with a different text: the reply is
#    the text e2e-plain.
# 3. The last message is a tool result: the reply is the text of the result.
#
# Each request goes to standard output as one JSON line, with the model, the
# messages, and the tool list. The test program reads these lines with
# "kubectl logs".
import http.server
import itertools
import json
import sys

MODELS = ["e2e", "e2e-private"]
PORT = 8080
calls = itertools.count(1)


def text_of(content):
    # The content of a message is a text, or a list of parts.
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        out = []
        for part in content:
            if isinstance(part, str):
                out.append(part)
            elif isinstance(part, dict) and isinstance(part.get("text"), str):
                out.append(part["text"])
        return "".join(out)
    return ""


def tool_names(tools):
    names = set()
    for tool in tools or []:
        if isinstance(tool, dict):
            fn = tool.get("function") if isinstance(tool.get("function"), dict) else tool
            if isinstance(fn.get("name"), str):
                names.add(fn["name"])
    return names


def decide(request):
    """Return ("text", text) or ("tool", name, arguments)."""
    messages = request.get("messages") or []
    last = messages[-1] if messages and isinstance(messages[-1], dict) else {}
    role = last.get("role")
    if role == "tool":
        return ("text", text_of(last.get("content")))
    if role == "user":
        text = text_of(last.get("content")).strip()
        try:
            obj = json.loads(text)
        except ValueError:
            obj = None
        if isinstance(obj, dict) and "tool" in obj:
            name = obj["tool"]
            if name not in tool_names(request.get("tools")):
                return ("text", "e2e-no-such-tool")
            return ("tool", name, obj.get("arguments") or {})
    return ("text", "e2e-plain")


class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, fmt, *args):
        pass

    def send_json(self, status, obj):
        body = json.dumps(obj).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path.split("?", 1)[0].rstrip("/") == "/v1/models":
            self.send_json(200, {"object": "list", "data": [
                {"id": m, "object": "model", "created": 0, "owned_by": "e2e"} for m in MODELS]})
            return
        self.send_json(404, {"error": {"message": "not found"}})

    def do_POST(self):
        if self.path.split("?", 1)[0].rstrip("/") != "/v1/chat/completions":
            self.send_json(404, {"error": {"message": "not found"}})
            return
        length = int(self.headers.get("Content-Length") or 0)
        try:
            request = json.loads(self.rfile.read(length) or b"{}")
        except ValueError:
            self.send_json(400, {"error": {"message": "bad JSON"}})
            return
        if not isinstance(request, dict):
            self.send_json(400, {"error": {"message": "bad request"}})
            return
        model = request.get("model")
        print(json.dumps({"model": model, "stream": bool(request.get("stream")),
                          "messages": request.get("messages"), "tools": request.get("tools")}), flush=True)
        if model not in MODELS:
            self.send_json(404, {"error": {"message": "unknown model"}})
            return
        result = decide(request)
        n = next(calls)
        cid = "chatcmpl-e2e-%d" % n
        if result[0] == "tool":
            call = {"id": "call_e2e_%d" % n, "type": "function",
                    "function": {"name": result[1], "arguments": json.dumps(result[2])}}
            message, finish = {"role": "assistant", "content": None, "tool_calls": [call]}, "tool_calls"
            delta = {"role": "assistant", "content": None, "tool_calls": [dict(call, index=0)]}
        else:
            message, finish = {"role": "assistant", "content": result[1]}, "stop"
            delta = {"role": "assistant", "content": result[1]}
        usage = {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
        if not request.get("stream"):
            self.send_json(200, {"id": cid, "object": "chat.completion", "created": 0, "model": model,
                                 "choices": [{"index": 0, "message": message, "finish_reason": finish}],
                                 "usage": usage})
            return
        chunks = [
            {"id": cid, "object": "chat.completion.chunk", "created": 0, "model": model,
             "choices": [{"index": 0, "delta": delta, "finish_reason": None}]},
            {"id": cid, "object": "chat.completion.chunk", "created": 0, "model": model,
             "choices": [{"index": 0, "delta": {}, "finish_reason": finish}], "usage": usage},
        ]
        body = b"".join(b"data: " + json.dumps(c).encode() + b"\n\n" for c in chunks) + b"data: [DONE]\n\n"
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


if __name__ == "__main__":
    server = http.server.ThreadingHTTPServer(("0.0.0.0", PORT), Handler)
    print(json.dumps({"listen": PORT}), flush=True)
    sys.stdout.flush()
    server.serve_forever()
