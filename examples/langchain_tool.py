import json

import httpx
from langchain_core.tools import tool


def github_tool(socket_path: str):
    @tool
    def github_user() -> str:
        """Read the authenticated GitHub profile through the credential broker."""
        with httpx.Client(
            transport=httpx.HTTPTransport(uds=socket_path),
            timeout=35,
        ) as client:
            response = client.post(
                "http://broker/v1/call", json={"operation": "github-user"}
            )
        try:
            result = response.json()
        except ValueError:
            return json.dumps({"error": "invalid broker response"})
        return json.dumps(result)

    return github_user
