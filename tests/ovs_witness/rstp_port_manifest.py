#!/usr/bin/env python3
"""Redacted provenance for the disposable RSTP Port qualification binaries."""

import hashlib
import json
import os
from pathlib import Path
import re
import sys


def sha256(path):
    with path.open("rb") as source:
        return hashlib.file_digest(source, "sha256").hexdigest()


def main():
    build, extension, patch_digest, report = sys.argv[1:]
    build, extension, report = map(Path, (build, extension, report))
    modes = {
        "baseline": (True, False),
        "default": (False, False),
        "legacy": (True, False),
        "enabled": (True, True),
        "sanitized": (True, True),
    }
    inputs = json.loads((extension / "rstp-port-witness-3.3.9-inputs.json").read_text())
    patched_inputs = sorted((*inputs, "vswitchd/ovs-webui-stp-port-witness.inc"))
    result = {
        "status": "isolated-prototype",
        "source_commit": os.environ["FIXTURE_REVISION"],
        "upstream": json.loads((extension / "upstream.json").read_text()),
        "architecture": os.uname().machine,
        "witness_abi": "ovs-webui.stp-witness.v1",
        "port_witness_abi": "ovs-webui.stp-port-witness.v1",
        "patch_sha256": patch_digest,
        "fixture_sha256": sha256(Path(__file__).with_name("prototype.py")),
        "decoder_sha256": sha256(build / "decoder"),
        "base_patch_sha256": sha256(extension / "witness.patch"),
        "baseline_inputs": inputs,
        "patched_inputs": {name: sha256(build / "patched-source" / name) for name in patched_inputs},
        "variants": {},
        "manager_write_admission": False,
    }
    for mode, (bridge_witness, port_witness) in modes.items():
        root = build / mode
        header = (root / "config.h").read_text()
        expected = {
            "ENABLE_OVS_WEBUI_WITNESS": bridge_witness,
            "ENABLE_OVS_WEBUI_STP_PORT_WITNESS": port_witness,
            "ENABLE_OVS_WEBUI_STP_PORT_WITNESS_DIAGNOSTICS": mode == "sanitized",
            "ENABLE_OVS_WEBUI_OWNED_VPORT_DIAGNOSTICS": mode == "sanitized",
        }
        for name, enabled in expected.items():
            if bool(re.search(rf"^#define {name} 1$", header, re.MULTILINE)) != enabled:
                raise SystemExit(f"Unexpected {name} in {mode}")
        result["variants"][mode] = {
            "bridge_witness": bridge_witness,
            "port_witness": port_witness,
            "source": "baseline" if mode == "baseline" else "patched",
            "sanitizers": ["address", "undefined"] if mode == "sanitized" else [],
            "port_binding_diagnostics": mode == "sanitized",
            "owned_vport_diagnostics": mode == "sanitized",
            "binaries": {
                executable: sha256(root / executable)
                for executable in (
                    "ovsdb/ovsdb-client",
                    "ovsdb/ovsdb-server",
                    "ovsdb/ovsdb-tool",
                    "utilities/ovs-appctl",
                    "utilities/ovs-vsctl",
                    "vswitchd/ovs-vswitchd",
                )
            },
        }
    with report.open("x", encoding="utf-8") as output:
        json.dump(result, output, indent=2, sort_keys=True)
        output.write("\n")


if __name__ == "__main__":
    main()
