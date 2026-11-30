import json, os
from pathlib import Path
p = Path.home() / "profile/Default/Preferences"
import tempfile
p.parent.mkdir(parents=True, exist_ok=True)
try:
    loaded = json.loads(p.read_text()) if p.exists() else {}
except (OSError, ValueError):
    loaded = None
d = loaded if isinstance(loaded, dict) else {}
if p.exists() and not isinstance(loaded, dict) and p.stat().st_size > 0:
    # Keep a damaged file beside the new one instead of losing its settings.
    import time
    backup = p.with_name("%s.corrupt-%s-%d" % (p.name, time.strftime("%Y%m%d%H%M%S"), os.getpid()))
    os.replace(p, backup)
if not isinstance(d.get("intl"), dict):
    d["intl"] = {}
d["intl"]["accept_languages"] = os.environ["CAGE_LANGUAGE"]
d["intl"]["selected_languages"] = os.environ["CAGE_LANGUAGE"]
if not isinstance(d.get("translate"), dict):
    d["translate"] = {}
d["translate"]["enabled"] = False
d["credentials_enable_service"] = False
if not isinstance(d.get("profile"), dict):
    d["profile"] = {}
d["profile"]["password_manager_enabled"] = False
theme = os.environ.get("CAGE_GUEST_THEME", "")
if theme in ("light", "dark"):
    if not isinstance(d.get("browser"), dict):
        d["browser"] = {}
    if not isinstance(d["browser"].get("theme"), dict):
        d["browser"]["theme"] = {}
    d["browser"]["theme"]["color_scheme2"] = 2 if theme == "dark" else 1
fd, name = tempfile.mkstemp(prefix=".Preferences-", dir=p.parent)
try:
    with os.fdopen(fd, "w") as f:
        f.write(json.dumps(d))
        f.flush()
        os.fsync(f.fileno())
    os.replace(name, p)
    directory = os.open(p.parent, os.O_RDONLY)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)
except Exception:
    try:
        os.unlink(name)
    except OSError:
        pass
    raise
