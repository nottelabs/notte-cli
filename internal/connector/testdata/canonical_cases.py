"""Writes canonical_cases.json: payloads and the bytes the API hashes them as.

The API takes bundle_sha256 over
    json.dumps(payload, sort_keys=True, separators=(",", ":"), ensure_ascii=False)
(ManagedAuthService._bundle_sha256 in notte-api), so this runs that exact call
on strings chosen to break a naive encoder: every C0 control, DEL, the two
line separators JSON allows raw and JavaScript does not, HTML-significant
characters, astral-plane characters, and keys whose byte order and code-point
order could disagree.

    python3 internal/connector/testdata/canonical_cases.py
"""

import hashlib
import json
from pathlib import Path

controls = "".join(chr(c) for c in range(0x20))
cases = [
    {"name": "controls", "payload": {"s": controls + "\x7f"}},
    {"name": "separators_and_html", "payload": {"s": "a b c <script>&amp;</script> 'q' \"dq\" \\ /"}},
    {"name": "astral_and_accents", "payload": {"s": "café ü 日本語 🙂 𝔘𝔫𝔦𝔠𝔬𝔡𝔢", "é": 1, "e": 2, "z": 3, "Z": 4, "🙂": 5}},
    {
        "name": "bundle_shape",
        "payload": {
            "schema_version": 1,
            "revision": 7,
            "template": {
                "slug": "opentable-restaurants",
                "name": "OpenTable for Restaurants",
                "login_url": None,
                "allowed_domains": ["opentable.com", "www.opentable.com"],
                "supports_totp": False,
                "requires_headful": True,
                "method": "Email & password",
            },
            "login_function": {"name": "L", "description": "", "source": "def run(session_id: str):\n\treturn 1\r\n", "sha256": "0" * 64},
            "empty_list": [],
            "empty_object": {},
        },
    },
]
for case in cases:
    canonical = json.dumps(case["payload"], sort_keys=True, separators=(",", ":"), ensure_ascii=False)
    case["canonical"] = canonical
    case["sha256"] = hashlib.sha256(canonical.encode("utf-8")).hexdigest()

out = Path(__file__).with_name("canonical_cases.json")
out.write_text(json.dumps(cases, indent=2, ensure_ascii=True) + "\n", encoding="utf-8")
