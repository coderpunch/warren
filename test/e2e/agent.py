# The simulated agent of the end-to-end test (specification 01, section 5.5,
# open item O11, option (a)). Case E40 writes this file to
# /home/user/e2e_agent.py in the sandbox of the policy agent. That policy
# registers it with the variable OPEN_TERMINAL_ACP_AGENTS as the agent e2e.
#
# It uses ACP version 1 on standard input and standard output: one JSON-RPC
# 2.0 message on each line. The messages come from open item O14
# (open-terminal-api.md, section 3.9, and protocol.md, section 4.7).
# - initialize: protocolVersion 1. It gives no loadSession.
# - session/new: a session ID, and one model with the name e2e.
# - session/set_model: an empty result.
# - session/prompt: one notification agent_message_chunk with the text
#   e2e-agent-ok, then the result stopReason end_turn.
# - Each other request gets the error -32601. A notification gets no reply.
# It asks for no tool and no permission. It uses only the standard library.
import json
import sys
import uuid

REPLY_TEXT = "e2e-agent-ok"
MODELS = {"availableModels": [{"modelId": "e2e", "name": "e2e"}], "currentModelId": "e2e"}


def send(obj):
    # Each line of standard output must be JSON.
    sys.stdout.write(json.dumps(obj, separators=(",", ":")) + "\n")
    sys.stdout.flush()


def result(rid, value):
    send({"jsonrpc": "2.0", "id": rid, "result": value})


def handle(msg):
    if not isinstance(msg, dict) or "method" not in msg:
        return  # a reply to a request of the agent: the agent sends none
    method, rid = msg.get("method"), msg.get("id")
    params = msg.get("params") if isinstance(msg.get("params"), dict) else {}
    if rid is None:
        return  # a notification, for example session/cancel
    if method == "initialize":
        result(rid, {"protocolVersion": 1, "agentCapabilities": {}, "authMethods": []})
    elif method == "session/new":
        result(rid, {"sessionId": "e2e-" + uuid.uuid4().hex, "models": MODELS})
    elif method == "session/set_model":
        result(rid, {})
    elif method == "session/prompt":
        send({"jsonrpc": "2.0", "method": "session/update", "params": {
            "sessionId": params.get("sessionId"),
            "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": REPLY_TEXT}}}})
        result(rid, {"stopReason": "end_turn"})
    else:
        send({"jsonrpc": "2.0", "id": rid, "error": {"code": -32601, "message": "Method not found"}})


def main():
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            msg = json.loads(line)
        except ValueError:
            continue
        handle(msg)


if __name__ == "__main__":
    main()
