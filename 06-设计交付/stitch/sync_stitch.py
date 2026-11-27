#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
Stitch Synchronization Client
Connects to Google Stitch MCP server (https://stitch.googleapis.com/mcp)
to automate project creation, design system creation, and screen generation.
"""

import os
import sys
import json
import urllib.request
import urllib.error
from pathlib import Path

MANIFEST_FILE = Path(__file__).parent / "manifest.json"
DESIGN_MD_FILE = Path(__file__).parent / "DESIGN.md"

STITCH_MCP_URL = os.environ.get("STITCH_HOST", "https://stitch.googleapis.com/mcp")

def get_auth_headers():
    api_key = os.environ.get("STITCH_API_KEY")
    if api_key:
        return {"Content-Type": "application/json", "X-Goog-Api-Key": api_key}
    
    # Try oauth token
    token = os.environ.get("STITCH_ACCESS_TOKEN")
    if not token:
        # Check gemini jetski token
        token_file = Path(os.path.expanduser("~/.gemini/jetski-standalone-oauth-token"))
        if token_file.exists():
            try:
                data = json.loads(token_file.read_text())
                token = data.get("token", {}).get("access_token")
            except Exception:
                pass
    
    if not token:
        print("[!] No authentication found. Please set STITCH_API_KEY or STITCH_ACCESS_TOKEN.")
        sys.exit(1)
        
    headers = {
        "Content-Type": "application/json",
        "Authorization": f"Bearer {token}"
    }
    project_id = os.environ.get("STITCH_PROJECT_ID") or os.environ.get("GOOGLE_CLOUD_PROJECT")
    if project_id:
        headers["X-Goog-User-Project"] = project_id
    return headers

def call_stitch_tool(name, args):
    headers = get_auth_headers()
    payload = {
        "jsonrpc": "2.0",
        "id": 1,
        "method": "tools/call",
        "params": {
            "name": name,
            "arguments": args
        }
    }
    req = urllib.request.Request(STITCH_MCP_URL, data=json.dumps(payload).encode("utf-8"), headers=headers)
    try:
        with urllib.request.urlopen(req) as resp:
            return json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        err_msg = e.read().decode("utf-8")
        print(f"[!] HTTP Error {e.code}: {err_msg}")
        return {"isError": True, "error": err_msg}
    except Exception as e:
        print(f"[!] Error: {e}")
        return {"isError": True, "error": str(e)}

def main():
    print("=" * 60)
    print(" IPCheck Desktop · Stitch MCP Project Sync Tool")
    print("=" * 60)
    
    if not MANIFEST_FILE.exists():
        print(f"[!] Manifest file not found: {MANIFEST_FILE}")
        sys.exit(1)
        
    manifest = json.loads(MANIFEST_FILE.read_text(encoding="utf-8"))
    screens = manifest.get("screens", [])
    print(f"[*] Loaded {len(screens)} screens from manifest.")
    
    print("\n1. Creating Stitch Project: 'IPCheck Desktop'...")
    res = call_stitch_tool("create_project", {"title": "IPCheck Desktop (节点体检台)"})
    print("Response:", json.dumps(res, indent=2, ensure_ascii=False))
    
    if res.get("isError"):
        print("\n[!] Project creation failed. If Stitch API is disabled on your GCP project,")
        print("    please enable stitch.googleapis.com or provide an API Key via STITCH_API_KEY.")
        sys.exit(1)
        
    project_name = res.get("result", {}).get("name")
    print(f"[✓] Project created: {project_name}")
    
    # Upload DESIGN.md
    if DESIGN_MD_FILE.exists():
        print("\n2. Uploading DESIGN.md to project...")
        design_content = DESIGN_MD_FILE.read_text(encoding="utf-8")
        res_ds = call_stitch_tool("upload_design_md", {"project": project_name, "content": design_content})
        print("[✓] Design System uploaded:", res_ds)
        
    print(f"\n3. Ready to generate {len(screens)} screens. Execute screen-by-screen in Stitch.")

if __name__ == "__main__":
    main()
