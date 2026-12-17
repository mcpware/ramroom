"""Exercise packaging with tiny stand-ins for the six Go executables."""
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import unittest
import zipfile

ROOT = Path(__file__).resolve().parents[1]

class ReleaseTest(unittest.TestCase):
    def test_assets_and_consumers(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            for directory in ("scripts", "packaging", "plugin/bin"):
                shutil.copytree(ROOT / directory, root / directory)
            fake = root / "go"
            fake.write_text('#!/bin/sh\nwhile [ "$1" != -o ]; do shift; done\nprintf "%s/%s" "$GOOS" "$GOARCH" > "$2"\nchmod +x "$2"\n')
            fake.chmod(0o755)
            env = dict(os.environ, PATH=f'{root}:{os.environ["PATH"]}')
            subprocess.run(["sh", "scripts/build-release.sh", "2.3.4"], cwd=root, env=env, check=True)
            dist = root / "dist"
            checks = dict(line.split()[::-1] for line in (dist / "SHA256SUMS").read_text().splitlines())
            self.assertEqual(len(checks), 12)
            for name, digest in checks.items():
                self.assertEqual(hashlib.sha256((dist / name).read_bytes()).hexdigest(), digest)
            plugin = root / "plugin/bin"
            self.assertEqual((plugin / "VERSION").read_text().strip(), "2.3.4")
            raw = dict(line.split()[::-1] for line in (plugin / "SHA256SUMS").read_text().splitlines())
            self.assertEqual(raw, {k:v for k,v in checks.items() if not k.endswith((".zip", ".tar.gz"))})
            formula = (dist / "ramroom.rb").read_text()
            self.assertEqual((root / "Formula/ramroom.rb").read_text(), formula)
            installer = next((root / "packaging/winget").glob("*.installer.yaml")).read_text()
            for name, digest in checks.items():
                if name.endswith(".zip"):
                    with zipfile.ZipFile(dist / name) as archive:
                        self.assertEqual(archive.read("ramroom.exe"), (dist / (name[:-4]+".exe")).read_bytes())
                    self.assertIn(digest.upper(), installer.upper())
                    self.assertIn("v2.3.4/" + name, installer)
                elif name.endswith(".tar.gz"):
                    with tarfile.open(dist / name) as archive:
                        self.assertEqual(archive.extractfile("ramroom").read(), (dist / name[:-7]).read_bytes())
                    self.assertIn(digest, formula)
            (dist / "SHA256SUMS").write_text("")
            self.assertNotEqual(subprocess.run(["sh","scripts/release-formula.sh","2.3.4"], cwd=root).returncode, 0)

if __name__ == "__main__":
    unittest.main()
