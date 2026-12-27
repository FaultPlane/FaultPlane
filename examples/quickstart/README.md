# Zero-Config FaultPlane Quickstart (30 Seconds)

Point any OpenAI-compatible SDK at your local FaultPlane gateway (`http://localhost:9090/v1`) with a single `base_url` / `baseURL` change.

## 1. Start FaultPlane

```bash
go run ./cmd/daemon
```

## 2. Run the Python Example

```bash
pip install openai
export OPENAI_API_KEY="sk-..."
python3 examples/quickstart/openai_stream.py
```

## 3. Run the Node.js Example

```bash
npm install openai
export OPENAI_API_KEY="sk-..."
node examples/quickstart/openai_stream.mjs
```
