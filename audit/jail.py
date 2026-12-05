"""Offline macOS Seatbelt boundary for untrusted Go grading commands.

The caller supplies a quiescent candidate checkout, a trusted artifact directory
(not itself exposed), and a curated, pre-expanded, dependency-only Go module
cache. Treat everything in that module cache as public to the candidate. The
shared build cache is *not* exposed: Go archives can contain private source and
there is no read-only fallback GOCACHE. Each context builds from a cold cache.

Use [*prefix, command, ...], cwd=repo, env=env, close_fds=True and pipes or
DEVNULL for stdio. Build -o under env['TMPDIR'], not directly in artifact_dir.
Use the same prefix for tests and the resulting binary. Do not run host tools
on candidate-controlled paths (including following links in scratch). This is
a filesystem/network policy, not a CPU/disk quota or process lifetime manager.
"""

from contextlib import contextmanager
import os
from pathlib import Path
import shutil
import stat
import sys
import tempfile


def _directory(path):
    # Reject redirected grants, particularly a candidate-controlled `repo` or
    # `artifact` symlink. Only normalize the standard macOS /tmp and /var links.
    path = Path(path).absolute()
    if '..' in path.parts:
        raise ValueError(f'parent traversal in jail root: {path}')
    for alias in ('/tmp', '/var'):
        if Path(alias) in (path, *path.parents):
            path = Path('/private') / path.relative_to('/')
            break
    if path.resolve(strict=True) != path or not path.is_dir():
        raise ValueError(f'not a real directory: {path}')
    if path in (Path.home(), *Path.home().parents, *Path(__file__).resolve().parents,
                Path('/private'), Path('/private/tmp'), Path('/private/var')):
        raise ValueError(f'overly broad jail root: {path}')
    return path


def _check_checkout(repo):
    # A symlink is mediated at its target by Seatbelt. A *hard link* has no
    # target pathname to mediate: reject multiply-linked files before granting
    # access. Inspect inode metadata only, never open or follow candidate files.
    def raise_error(error):
        raise error

    for _, dirs, files, fd in os.fwalk(repo, follow_symlinks=False, onerror=raise_error):
        for name in dirs + files:
            info = os.stat(name, dir_fd=fd, follow_symlinks=False)
            if stat.S_ISDIR(info.st_mode):
                continue
            if info.st_nlink == 1 and (stat.S_ISREG(info.st_mode) or stat.S_ISLNK(info.st_mode)):
                continue
            raise ValueError('candidate checkout contains a hard link or special file')


def _goroot():
    # Never resolve a compiler through the candidate's cwd, PATH or `go env`.
    for go in ('/opt/homebrew/bin/go', '/usr/local/go/bin/go', '/usr/local/bin/go'):
        exe = Path(go).resolve()
        root = exe.parent.parent
        if (exe == root / 'bin/go' and exe.is_file() and (root / 'src/runtime').is_dir()
                and (root / 'pkg/tool').is_dir()
                and (root == Path('/usr/local/go') or any(
                    d in root.parents for d in (Path('/opt/homebrew/Cellar/go'),
                                                Path('/usr/local/Cellar/go'))))):
            return root
    raise RuntimeError('no supported system Go installation')


# Parameters keep untrusted characters in paths out of SBPL source. The CLT
# Python framework is for running the trusted probe driver (and all its file
# I/O) under this same boundary; the driver itself can arrive on stdin.
_PROFILE = '''(version 1)
(deny default)
(allow process-fork)
(allow signal (target self))
(allow sysctl-read (sysctl-name-prefix "hw.") (sysctl-name-prefix "kern.os")
                   (sysctl-name "kern.argmax") (sysctl-name "kern.usrstack64"))
(define tools (require-any (subpath "/bin") (subpath "/usr/bin")
                           (subpath "/Library/Developer/CommandLineTools/Library/Frameworks/Python3.framework")
                           (subpath (param "GOROOT"))))
(define libraries (require-any (subpath "/usr/lib") (subpath "/System/Library")
                               (subpath "/System/Volumes/Preboot/Cryptexes/OS/usr/lib")))
; realpath(3) needs to stat path components, not list their directories.
(allow file-read-metadata
       (path-ancestors "/Library/Developer/CommandLineTools/Library/Frameworks/Python3.framework"
                       (param "REPO") (param "SCRATCH") (param "MODULES") (param "GOROOT")))
(allow file-read* file-map-executable tools libraries
       (subpath (param "REPO")) (subpath (param "MODULES")) (subpath (param "SCRATCH")))
(allow process-exec tools (subpath (param "SCRATCH")))
(deny file-read* file-map-executable (subpath (param "GITDIR")))
(allow file-read* (literal "/") (literal "/private/var/select/sh")
                  (literal "/dev/null") (literal "/dev/urandom")
                  (literal "/dev/random"))
(allow file-write* (subpath (param "SCRATCH")))
(allow file-write-data (literal "/dev/null"))
'''


@contextmanager
def jail(repo, artifact_dir, read_only_modules, read_only_build_cache):
    """Yield (argv prefix, replacement env); reap subprocesses before exiting.

    All inputs are trusted, disjoint directory names (never inferred from the
    submission). Checkout hard links and special files are rejected. The caller
    must keep inputs stable and stop any candidate processes from prior phases.
    read_only_build_cache can be None; if supplied it must never overlap a grant.
    """
    if sys.platform != 'darwin' or not os.access('/usr/bin/sandbox-exec', os.X_OK):
        raise RuntimeError('grading requires macOS sandbox-exec')
    repo, artifact, modules = map(_directory, (repo, artifact_dir, read_only_modules))
    goroot = _goroot()
    roots = [repo, artifact, modules, goroot]
    if read_only_build_cache is not None:
        roots.append(_directory(read_only_build_cache))
    for i, root in enumerate(roots):
        if any(root == other or root in other.parents or other in root.parents
               for other in roots[:i]):
            raise ValueError('jail directories must not overlap')
    _check_checkout(repo)

    # Do not use TemporaryDirectory's permission-repair callback: on older
    # macOS Pythons it chmods paths supplied by the candidate during cleanup.
    if not shutil.rmtree.avoids_symlink_attacks:
        raise RuntimeError('symlink-safe scratch cleanup unavailable')
    scratch = Path(tempfile.mkdtemp(prefix='jail-', dir=artifact))
    try:
        dirs = ('home', 'tmp', 'gocache', 'gopath', 'config', 'state', 'cache')
        for name in dirs:
            (scratch / name).mkdir(mode=0o700)
        env = dict(PATH=f'{goroot}/bin:/usr/bin:/bin', HOME=str(scratch / 'home'),
                   TMPDIR=str(scratch / 'tmp'), XDG_CONFIG_HOME=str(scratch / 'config'),
                   XDG_STATE_HOME=str(scratch / 'state'), XDG_CACHE_HOME=str(scratch / 'cache'),
                   GOROOT=str(goroot), GOCACHE=str(scratch / 'gocache'),
                   GOPATH=str(scratch / 'gopath'), GOMODCACHE=str(modules),
                   GOENV='off', GOWORK='off', GOTOOLCHAIN='local', GOPROXY='off',
                   GOSUMDB='off', GOVCS='*:off', GOTELEMETRY='off', CGO_ENABLED='0',
                   GOFLAGS='-mod=readonly -buildvcs=false', LC_ALL='C')
        prefix = ['/usr/bin/sandbox-exec']
        for key, path in (('REPO', repo), ('SCRATCH', scratch), ('MODULES', modules),
                          ('GOROOT', goroot), ('GITDIR', repo / '.git')):
            prefix += ['-D', f'{key}={path}']
        prefix += ['-p', _PROFILE]
        yield prefix, env
    finally:
        # On a hostile/undeletable tree, fail rather than following links or
        # fixing permissions as the trusted parent. Keep artifact_dir private.
        shutil.rmtree(scratch)
