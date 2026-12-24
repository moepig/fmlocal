"""Check the complete asset set before creating a tag and again after transfer."""

import hashlib
import tarfile

BINARY = "fmlocal"


def expected(version):
    return {f"{BINARY}_{version}_{system}_{arch}.tar.gz"
            for system in ("linux", "darwin") for arch in ("amd64", "arm64")}


def sha256(path):
    with path.open("rb") as stream:
        return "sha256:" + hashlib.file_digest(stream, "sha256").hexdigest()


def verify(directory, version):
    names = expected(version.removeprefix("v"))
    manifest = directory / "checksums.txt"
    hashes = {}
    for line in manifest.read_text().splitlines():
        digest, name = line.split("  ")
        if name not in names or name in hashes:
            raise ValueError("Unexpected or duplicate asset")
        path = directory / name
        if not path.is_file() or not path.stat().st_size or sha256(path) != "sha256:" + digest:
            raise ValueError("Asset checksum mismatch: " + name)
        with tarfile.open(path) as archive:
            if not archive.getmember(BINARY).size:
                raise ValueError("Empty archive binary")
        hashes[name] = "sha256:" + digest
    if hashes.keys() != names:
        raise ValueError("Missing release assets")
    hashes[manifest.name] = sha256(manifest)
    return hashes
