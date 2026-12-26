"""Local Ollama streaming failover demo through FaultPlane."""

import json
import urllib.request

payload = {
    "model": "llama3.2:latest",
    "messages": [{"role": "user", "content": "Explain FaultPlane recovery briefly."}],
    "stream": True,
}
request = urllib.request.Request(
    "http://127.0.0.1:8080/v1/chat/completions",
    data=json.dumps(payload).encode("utf-8"),
    headers={"Content-Type": "application/json"},
)
print("=== FaultPlane Ollama Streaming Failover Demo ===")
with urllib.request.urlopen(request, timeout=120) as response:
    for line in response:
        line = line.decode("utf-8").strip()
        if line.startswith("data: ") and line != "data: [DONE]":
            chunk = json.loads(line[6:])
            text = chunk["choices"][0].get("delta", {}).get("content", "")
            print(text, end="", flush=True)
print("\n=== Stream complete ===")
