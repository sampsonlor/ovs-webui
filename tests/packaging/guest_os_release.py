"""Read only the two OS identity fields required by a Linux package test."""


def read_guest_os_release(path="/etc/os-release"):
    import re

    with open(path, "rb") as source:
        content = source.read(16385)
    if not 0 < len(content) <= 16384:
        raise ValueError("invalid guest os-release size")
    identity = {}
    for line in content.decode("utf-8").split("\n"):
        name, equals, value = line.partition("=")
        key = name.strip()
        if key not in ("ID", "VERSION_ID"):
            continue
        match = re.fullmatch(r"""(?P<quote>['\"]?)(?P<value>[a-z0-9][a-z0-9._-]*)(?P=quote)""", value)
        if not equals or name != key or key in identity or not match:
            raise ValueError("invalid or repeated guest OS identity field")
        identity[key] = match["value"]
    if set(identity) != {"ID", "VERSION_ID"}:
        raise ValueError("missing guest OS identity field")
    return identity
