# FaultPlane Ollama Streaming Failover Demo

Demonstrates request-level failover to a local Ollama backup and streaming through FaultPlane without a paid API key.

## Prerequisites

- FaultPlane daemon built locally
- Ollama installed and running
- Model: llama3.2:latest

## Configure FaultPlane

Set OLLAMA_BASE_URL=http://127.0.0.1:11435/v1 and BACKUP_UPSTREAM_URL=http://127.0.0.1:11434/v1 before starting the daemon on port 8080.

## Run

From the repository root, run: python .\examples\ollama\streaming_failover_demo.py

The demo shows failover before streaming begins. It does not demonstrate recovery from a worker disconnect after stream output has started.
