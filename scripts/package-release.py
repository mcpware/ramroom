"""Build deterministic archives and bind each installer to the asset it downloads."""
import gzip
import hashlib
from pathlib import Path
import re
import sys
import tarfile
import zipfile

DIST = Path("dist")
PLUGIN = Path("plugin/bin")


def checksum(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def sums(entries):
    return "".join(f"{digest}  {name}\n" for name, digest in sorted(entries.items()))


def formula(version, hashes):
    text = Path("packaging/homebrew/ramroom.rb").read_text().replace("@VERSION@", version)
    for os in ("linux", "darwin"):
        for arch in ("amd64", "arm64"):
            asset = f"ramroom-{os}-{arch}.tar.gz"
            digest = hashes.get(asset, "")
            if not re.fullmatch("[a-f0-9]{64}", digest):
                raise ValueError(f"missing or invalid checksum for {asset}")
            text = text.replace(f"@SHA256_{os}_{arch}@", digest)
    return text


def archive(binary):
    if binary.suffix == ".exe":
        target = binary.with_suffix(".zip")
        with zipfile.ZipFile(target, "w") as out:
            entry = zipfile.ZipInfo("ramroom.exe")
            entry.create_system = 3
            entry.external_attr = 0o100755 << 16
            out.writestr(entry, binary.read_bytes(), compress_type=zipfile.ZIP_DEFLATED)
    else:
        target = binary.with_suffix(".tar.gz")
        with target.open("wb") as raw, gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0) as gz:
            with tarfile.open(mode="w", fileobj=gz) as out, binary.open("rb") as data:
                entry = tarfile.TarInfo("ramroom")
                entry.mode = 0o755
                entry.size = binary.stat().st_size
                out.addfile(entry, data)
    return target


def winget(version, hashes):
    updates = {}
    for path in Path("packaging/winget").glob("*.yaml"):
        text = re.sub(r"(?m)^PackageVersion: .+$", f"PackageVersion: {version}", path.read_text())
        if path.name.endswith(".installer.yaml"):
            for arch in ("amd64", "arm64"):
                asset = f"ramroom-windows-{arch}.zip"
                pattern = rf"(?m)(/releases/download/v)[^/\n]+/{re.escape(asset)}\n( +InstallerSha256: )[^\n]+"
                text, count = re.subn(pattern, rf'\g<1>{version}/{asset}\n\g<2>"{hashes[asset].upper()}"', text)
                if count != 1:
                    raise ValueError(f"expected one winget installer for {asset}")
        updates[path] = text
    return updates


def package(version, stage):
    binaries = sorted(stage.glob("ramroom-*"))
    raw = {path.name: checksum(path) for path in binaries}
    hashes = dict(raw)
    for binary in binaries:
        packed = archive(binary)
        hashes[packed.name] = checksum(packed)
    (stage / "SHA256SUMS").write_text(sums(hashes))
    (stage / "ramroom.rb").write_text(formula(version, hashes))
    metadata = winget(version, hashes)
    Path("Formula").mkdir(exist_ok=True)
    metadata[Path("Formula/ramroom.rb")] = (stage / "ramroom.rb").read_text()
    metadata[PLUGIN / "VERSION"] = version + "\n"
    metadata[PLUGIN / "SHA256SUMS"] = sums(raw)
    for path in stage.iterdir():
        path.replace(DIST / path.name)
    for path, text in metadata.items():
        tmp = path.with_suffix(path.suffix + ".tmp")
        tmp.write_text(text)
        tmp.replace(path)


if __name__ == "__main__":
    command, version, *args = sys.argv[1:]
    if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?", version):
        sys.exit(f"invalid release version: {version}")
    if command == "package":
        package(version, Path(args[0]))
    elif command == "formula":
        hashes = {}
        for line in (DIST / "SHA256SUMS").read_text().splitlines():
            digest, name = line.split()
            if name in hashes:
                sys.exit(f"duplicate checksum for {name}")
            hashes[name] = digest
        (DIST / "ramroom.rb").write_text(formula(version, hashes))
    elif command != "check-version":
        sys.exit(f"unknown command: {command}")
