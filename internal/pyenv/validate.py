"""Validate a bundled artifact against the runtime's own rules.

Reads {"source": str, "allowed_imports": [str], "connector_role": str?} on stdin and writes a verdict
as JSON on stdout. Never raises for a rejected script: a non-zero exit would
be indistinguishable from the interpreter or the SDK being broken.

Why the allow list is injected rather than trusted:

The published notte-sdk carries its own ALLOWED_IMPORTS, and it is stale. At
1.8.31 it is an explicit 41-entry list with no httpcloak, httpx, bs4 or tqdm,
and it *includes* tempfile, which the runner discards. Running it unmodified
rejects functions that are deployed and serving traffic. So the validator's
machinery is reused for what it gets right - the entry point, forbidden nodes,
forbidden calls, relative imports - while the import question is answered from
GET /functions/health, which asks the runner.
"""

import ast
import json
import sys


def main() -> None:
    request = json.load(sys.stdin)
    source = request["source"]
    role = request.get("connector_role")

    errors = []

    # parse_script accepts two top-level run() definitions where the server
    # rejects them, so that is checked here rather than delegated.
    try:
        tree = ast.parse(source)
        runs = [n for n in tree.body if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef)) and n.name == "run"]
        if len(runs) > 1:
            lines = ", ".join(str(n.lineno) for n in runs)
            errors.append(f"multiple top-level run() definitions (lines {lines}); the runtime accepts exactly one")
    except SyntaxError as exc:
        json.dump({"ok": False, "stage": "syntax", "errors": [f"line {exc.lineno}: {exc.msg}"]}, sys.stdout)
        return

    if role:
        # A connector runs on the SDK 1.10 runner, whose upload policy lives in
        # the runner and in no installable package: notte_core 1.10 has no
        # ScriptValidator, and 1.9's would apply 1.9's rules. So a role is
        # checked for what can be checked faithfully here - the runtime's
        # import list, and managed-auth's own contract - and the runner's
        # policy is applied by the API on the import dry run.
        errors.extend(check_imports(tree, set(request["allowed_imports"])))
        errors.extend(check_contract(tree, role))
        errors.extend(check_annotations(tree, role))
        variables = [{"name": n, "type": None, "default": None} for n in run_parameters(tree)]
        json.dump({"ok": not errors, "stage": "validate", "errors": errors, "variables": variables}, sys.stdout)
        return

    try:
        from notte_core.ast import ScriptValidator
    except Exception as exc:  # pragma: no cover - environment, not input
        json.dump({"ok": False, "stage": "import", "errors": [f"cannot import notte_core.ast: {exc}"]}, sys.stdout)
        return

    # The runtime's list replaces the SDK's, and the SDK's denylist is emptied
    # so it cannot veto a name the runtime allows. Anything not in the runtime
    # list is simply absent, and check_valid_import rejects it.
    ScriptValidator.ALLOWED_IMPORTS = set(request["allowed_imports"])
    if hasattr(ScriptValidator, "DISALLOWED_STDLIB_IMPORTS"):
        ScriptValidator.DISALLOWED_STDLIB_IMPORTS = set()

    variables = []
    try:
        info = ScriptValidator.parse_script(source, restricted=True)
        variables = [
            {"name": v.name, "type": v.type, "default": v.default}
            for v in info.variables
        ]
    except Exception as exc:
        errors.append(f"{type(exc).__name__}: {exc}")

    json.dump({"ok": not errors, "stage": "validate", "errors": errors, "variables": variables}, sys.stdout)


def check_imports(tree, allowed):
    """Every import must be one the runtime allows; a submodule follows its root."""
    problems = []
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            names = [alias.name for alias in node.names]
        elif isinstance(node, ast.ImportFrom):
            if node.level:
                problems.append(f"line {node.lineno}: relative import left in the artifact")
                continue
            names = [node.module or ""]
        else:
            continue
        for name in names:
            if name not in allowed and name.split(".", 1)[0] not in allowed:
                problems.append(f"line {node.lineno}: import of {name!r} is not allowed by the runtime")
    return problems


def run_parameters(tree):
    runs = [n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == "run"]
    if not runs:
        return []
    args = runs[-1].args
    return [arg.arg for arg in (*args.posonlyargs, *args.args, *args.kwonlyargs)]


# A managed-auth connector role has a stricter contract than a function, and
# the two checks below are managed-auth's own (apps/back/managed-auth/scripts/
# deploy.py, check_contract and check_annotations), ported with their rules
# unchanged. They run on the bundled artifact, which is what the API receives.

# `Any` and `object` accept everything, so an annotation that is one of them
# checks nothing at all. Nested is fine and sometimes unavoidable -
# `model_dump()` genuinely returns `dict[str, Any]` - so only a whole
# annotation is rejected.
UNTYPED_ANNOTATIONS = ("Any", "object")


def _annotation_name(node):
    """The name of an annotation that is exactly `Any` or `object`, else None."""
    if isinstance(node, ast.Name):
        return node.id if node.id in UNTYPED_ANNOTATIONS else None
    if isinstance(node, ast.Attribute) and node.attr in UNTYPED_ANNOTATIONS:
        return node.attr
    # A forward reference: `x: "Any"` means exactly what `x: Any` means.
    if isinstance(node, ast.Constant) and isinstance(node.value, str):
        try:
            return _annotation_name(ast.parse(node.value, mode="eval").body)
        except SyntaxError:
            return None
    return None


def check_annotations(tree, role):
    problems = []
    for node in ast.walk(tree):
        found = []
        if isinstance(node, (ast.FunctionDef, ast.AsyncFunctionDef)):
            arguments = node.args
            for arg in (*arguments.posonlyargs, *arguments.args, *arguments.kwonlyargs):
                name = _annotation_name(arg.annotation)
                if name:
                    found.append((f"argument '{arg.arg}' of {node.name}()", name))
            name = _annotation_name(node.returns)
            if name:
                found.append((f"the return of {node.name}()", name))
        elif isinstance(node, ast.AnnAssign):
            name = _annotation_name(node.annotation)
            if name:
                found.append((f"'{ast.unparse(node.target)}'", name))
        for where, annotation in found:
            problems.append(
                f"line {node.lineno}: {role} annotates {where} as `{annotation}`, which accepts anything. "
                + "Name the real type - `RemoteSession` for a session - or a union of what can "
                + "actually arrive. `dict[str, Any]` and other nested uses are fine."
            )
    return problems


def _is_str(node):
    """Whether an annotation is `str`, written plainly or as a forward reference."""
    if isinstance(node, ast.Name):
        return node.id == "str"
    if isinstance(node, ast.Constant) and isinstance(node.value, str):
        return node.value.strip() == "str"
    return False


def check_contract(tree, role):
    """Local mirror of the server-side managed auth function contract check."""
    problems = []
    run_defs = [node for node in tree.body if isinstance(node, ast.FunctionDef) and node.name == "run"]
    if not run_defs:
        problems.append(f"{role} does not define run()")
    else:
        args = run_defs[-1].args
        names = [arg.arg for arg in (*args.posonlyargs, *args.args, *args.kwonlyargs)]
        if names != ["session_id"] or args.vararg or args.kwarg:
            problems.append(f"{role} must define run(session_id: str), found run({', '.join(names)})")
        else:
            # The API checks only the name, but the caller always passes the
            # session ID as a string, so another type fails only when it runs.
            annotation = (*args.posonlyargs, *args.args, *args.kwonlyargs)[0].annotation
            if not _is_str(annotation):
                found = ast.unparse(annotation) if annotation is not None else "nothing"
                problems.append(f"{role} must define run(session_id: str); it annotates session_id as {found}")

    for node in tree.body:
        if (
            isinstance(node, ast.Expr)
            and isinstance(node.value, ast.Call)
            and isinstance(node.value.func, ast.Name)
            and node.value.func.id == "run"
        ):
            problems.append(f"line {node.lineno}: {role} calls run() at module level; remove it")

    # A hand-built dict is only checked once it reaches the API, where every
    # way of getting it wrong surfaces as the same opaque "invalid
    # authentication result". Requiring the annotation moves that to authoring
    # time.
    expected = "LoginResult" if role == "login" else "VerifierResult"
    if run_defs:
        returns = run_defs[-1].returns
        annotation = ast.unparse(returns) if returns is not None else None
        if annotation != expected:
            problems.append(
                f"{role} must be declared `def run(session_id: str) -> {expected}` "
                + f"and return that model from the shared contract; found {annotation or 'no return annotation'}"
            )
    return problems


main()
