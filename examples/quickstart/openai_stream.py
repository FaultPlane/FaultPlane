import os
from openai import OpenAI

client = OpenAI(base_url="http://localhost:9090/v1", api_key=os.getenv("OPENAI_API_KEY", "fp-demo"))
stream = client.chat.completions.create(
    model="gpt-4o-mini",
    messages=[{"role": "user", "content": "Say hello from FaultPlane!"}],
    stream=True,
)
for chunk in stream:
    print(chunk.choices[0].delta.content or "", end="", flush=True)
print()
