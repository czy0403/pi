#!/usr/bin/env python3
"""Record published Vi Roam service image tags in the canonical VOS Feishu release sheet.

Safety rules:
- Write operations MUST use write-capable ~/.feishu.json (or explicit FEISHU_CONFIG_FILE).
- Read-only packaging credentials (.feishu.components.json) are explicitly rejected.
- Secret values are never printed.
- Existing component columns are reused; new component columns are appended right after
  the contiguous component block starting at column B (never skipping holes to far columns).
- Date rows use canonical YYYYMMDD format; legacy YYYY-MM-DD rows are matched and normalized.
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import re
import sys
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any

DEFAULT_SPREADSHEET_TOKEN = "Htotsn3oahO1zxt73YMcaB1zn8e"
DEFAULT_REPOSITORY_PREFIX = "swr.cn-southwest-2.myhuaweicloud.com/ictrek"
COMPONENT_RE = re.compile(r"^[a-z0-9][a-z0-9-]*$")
TAG_RE = re.compile(r"^[A-Za-z0-9._+-]+$")
REPO_RE = re.compile(r"^[A-Za-z0-9._/-]+$")
DATE_COMPACT_RE = re.compile(r"^(\d{4})(\d{2})(\d{2})$")
DATE_DASH_RE = re.compile(r"^(\d{4})-(\d{2})-(\d{2})$")
FORBIDDEN_CREDS_NAMES = {".feishu.components.json", "feishu.components.json"}


def col_name(index: int) -> str:
    """Convert 1-indexed column number to Excel column letters (1 -> A, 27 -> AA)."""
    if index < 1:
        raise ValueError(f"column index must be >= 1, got {index}")
    value = ""
    while index:
        index, rem = divmod(index - 1, 26)
        value = chr(65 + rem) + value
    return value


def cell_text(value: Any) -> str:
    """Extract plain trimmed text from a Feishu Sheets cell value."""
    if isinstance(value, str):
        return value.strip()
    if isinstance(value, list):
        return "".join(cell_text(part) for part in value).strip()
    if isinstance(value, dict):
        return str(value.get("text") or value.get("link") or "").strip()
    return "" if value is None else str(value).strip()


def normalize_date_cell(value: Any) -> str:
    """Normalize YYYYMMDD or legacy YYYY-MM-DD date string to YYYYMMDD; else return ''."""
    raw = cell_text(value)
    m = DATE_COMPACT_RE.fullmatch(raw)
    if m:
        return raw
    m = DATE_DASH_RE.fullmatch(raw)
    if m:
        return f"{m.group(1)}{m.group(2)}{m.group(3)}"
    return ""


def validate_date_arg(raw: str) -> str:
    norm = normalize_date_cell(raw)
    if not norm:
        raise ValueError(f"invalid --date value {raw!r}; expected YYYYMMDD or YYYY-MM-DD")
    dt.datetime.strptime(norm, "%Y%m%d")
    return norm


def validate_tag(tag: str) -> str:
    clean = tag.strip()
    if not clean or clean.lower() == "latest" or not TAG_RE.fullmatch(clean):
        raise ValueError(f"invalid or mutable image tag {tag!r}; expected immutable version tag")
    return clean


def validate_component(component: str) -> str:
    clean = component.strip()
    if not clean or not COMPONENT_RE.fullmatch(clean):
        raise ValueError(f"invalid component column name {component!r}; use lowercase hyphenated name")
    return clean


def validate_repository(repository: str) -> str:
    clean = repository.strip().rstrip("/")
    if not clean or ":" in clean.split("/")[-1] or "@" in clean or not REPO_RE.fullmatch(clean):
        raise ValueError(f"invalid repository URI {repository!r}; omit tag and digest")
    return clean


def resolve_component_column(headers: list[Any], repositories: list[Any], component: str) -> tuple[int, bool]:
    """Return (1-indexed column number, existed_flag).

    - First reuses any column whose row-1 header equals `component`.
    - Otherwise returns the first empty column right after the contiguous non-empty
      component block starting at column B (index 2). Does not jump over holes.
    """
    max_len = max(len(headers), len(repositories))
    for i in range(max_len):
        hdr = cell_text(headers[i]) if i < len(headers) else ""
        if hdr == component:
            return i + 1, True

    col = 2  # Column B
    while col - 1 < max_len:
        hdr = cell_text(headers[col - 1]) if col - 1 < len(headers) else ""
        repo = cell_text(repositories[col - 1]) if col - 1 < len(repositories) else ""
        if not hdr and not repo:
            return col, False
        col += 1
    return col, False


def find_date_row(date_rows: list[list[Any]], target_date: str, start_row: int = 4) -> tuple[int | None, bool]:
    """Search A<start_row>:A... for target_date (accepting YYYY-MM-DD).

    Returns (row_number_or_None, needs_normalization).
    """
    for offset, row in enumerate(date_rows):
        if not row:
            continue
        raw = cell_text(row[0])
        if normalize_date_cell(raw) == target_date:
            return start_row + offset, raw != target_date
    return None, False


def load_write_credentials(config_path: Path) -> tuple[str, str]:
    """Load write-capable Feishu credentials without ever accepting read-only package creds."""
    if config_path.name.lower() in FORBIDDEN_CREDS_NAMES:
        raise ValueError(
            f"refusing read-only packaging credentials file {config_path.name}; "
            "use write-capable ~/.feishu.json"
        )
    if not config_path.is_file():
        raise FileNotFoundError(f"missing Feishu write credentials file: {config_path}")
    try:
        data = json.loads(config_path.read_text(encoding="utf-8"))
    except json.JSONDecodeError as exc:
        raise ValueError(f"invalid JSON in Feishu credentials file: {config_path}") from exc
    if not isinstance(data, dict):
        raise ValueError(f"Feishu credentials file must contain a JSON object: {config_path}")
    missing = [k for k in ("feishu_app_id", "feishu_app_secret") if not str(data.get(k) or "").strip()]
    if missing:
        raise ValueError(f"missing field(s) in {config_path}: {', '.join(missing)}")
    return str(data["feishu_app_id"]).strip(), str(data["feishu_app_secret"]).strip()


def feishu_request(method: str, url: str, token: str = "", body: dict[str, Any] | None = None) -> dict[str, Any]:
    data = json.dumps(body).encode("utf-8") if body is not None else None
    headers = {"Content-Type": "application/json; charset=utf-8"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=30) as response:
            payload = json.load(response)
    except urllib.error.URLError as exc:
        raise RuntimeError(f"Feishu API request failed ({method}): {exc}") from exc
    if payload.get("code") != 0:
        raise RuntimeError(f"Feishu API error code={payload.get('code')} msg={payload.get('msg')}")
    return payload


def update_sheet(
    *,
    spreadsheet_token: str,
    sheet_title: str,
    component: str,
    repository: str,
    tag: str,
    target_date: str,
    config_path: Path,
    dry_run: bool,
) -> dict[str, Any]:
    if dry_run:
        return {
            "dry_run": True,
            "spreadsheet": spreadsheet_token,
            "sheet": sheet_title,
            "component": component,
            "repository": repository,
            "tag": tag,
            "date": target_date,
        }

    app_id, app_secret = load_write_credentials(config_path)
    login = feishu_request(
        "POST",
        "https://open.feishu.cn/open-apis/auth/v3/tenant_access_token/internal",
        body={"app_id": app_id, "app_secret": app_secret},
    )
    token = login["tenant_access_token"]
    base = "https://open.feishu.cn/open-apis/sheets"

    sheets = feishu_request("GET", f"{base}/v3/spreadsheets/{spreadsheet_token}/sheets/query", token)
    sheet = next((row for row in sheets["data"]["sheets"] if row["title"] == sheet_title), None)
    if sheet is None:
        raise RuntimeError(f"Feishu sheet not found: {sheet_title}")
    sheet_id = sheet["sheet_id"]

    hdr_rng = urllib.parse.quote(f"{sheet_id}!A1:ZZ2", safe="!")
    values = feishu_request(
        "GET",
        f"{base}/v2/spreadsheets/{spreadsheet_token}/values/{hdr_rng}?valueRenderOption=ToString",
        token,
    )
    rows = values.get("data", {}).get("valueRange", {}).get("values") or []
    headers = rows[0] if rows else []
    repositories = rows[1] if len(rows) > 1 else []
    column, existed = resolve_component_column(headers, repositories, component)

    col_count = int(sheet.get("grid_properties", {}).get("column_count", 0))
    if column > col_count:
        feishu_request(
            "POST",
            f"{base}/v2/spreadsheets/{spreadsheet_token}/dimension_range",
            token,
            {"dimension": {"sheetId": sheet_id, "majorDimension": "COLUMNS", "length": column - col_count}},
        )

    column_letter = col_name(column)
    date_rng = urllib.parse.quote(f"{sheet_id}!A4:A2000", safe="!")
    dates = feishu_request(
        "GET",
        f"{base}/v2/spreadsheets/{spreadsheet_token}/values/{date_rng}?valueRenderOption=ToString",
        token,
    )
    date_rows = dates.get("data", {}).get("valueRange", {}).get("values") or []
    row_number, needs_norm = find_date_row(date_rows, target_date, start_row=4)
    if row_number is None:
        feishu_request(
            "POST",
            f"{base}/v2/spreadsheets/{spreadsheet_token}/values_prepend",
            token,
            {"valueRange": {"range": f"{sheet_id}!A4:A4", "values": [[target_date]]}},
        )
        row_number = 4
    elif needs_norm:
        feishu_request(
            "PUT",
            f"{base}/v2/spreadsheets/{spreadsheet_token}/values",
            token,
            {"valueRange": {"range": f"{sheet_id}!A{row_number}:A{row_number}", "values": [[target_date]]}},
        )

    feishu_request(
        "PUT",
        f"{base}/v2/spreadsheets/{spreadsheet_token}/values",
        token,
        {
            "valueRange": {
                "range": f"{sheet_id}!{column_letter}1:{column_letter}2",
                "values": [[component], [repository]],
            }
        },
    )
    feishu_request(
        "PUT",
        f"{base}/v2/spreadsheets/{spreadsheet_token}/values",
        token,
        {
            "valueRange": {
                "range": f"{sheet_id}!{column_letter}{row_number}:{column_letter}{row_number}",
                "values": [[tag]],
            }
        },
    )
    return {
        "dry_run": False,
        "sheet": sheet_title,
        "cell": f"{column_letter}{row_number}",
        "component": component,
        "column_reused": existed,
        "repository": repository,
        "tag": tag,
        "date": target_date,
    }


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sheet", required=True, help="Target Feishu sheet title (e.g. AMD_with_cuda)")
    parser.add_argument("--component", required=True, help="Component column header (e.g. vi-roam-gateway or vi-roam)")
    parser.add_argument("--tag", required=True, help="Immutable image tag to record")
    parser.add_argument(
        "--repository",
        default="",
        help=f"Repository URI without tag (default: {DEFAULT_REPOSITORY_PREFIX}/<component>)",
    )
    parser.add_argument(
        "--date",
        default=dt.datetime.now().strftime("%Y%m%d"),
        help="Date row value in YYYYMMDD or YYYY-MM-DD (default: today)",
    )
    parser.add_argument(
        "--spreadsheet-token",
        default=os.getenv("FEISHU_SPREADSHEET_TOKEN", DEFAULT_SPREADSHEET_TOKEN),
        help="Feishu spreadsheet token",
    )
    parser.add_argument(
        "--config",
        default=os.getenv("FEISHU_CONFIG_FILE", str(Path.home() / ".feishu.json")),
        help="Write-capable Feishu credentials JSON path (default: ~/.feishu.json)",
    )
    parser.add_argument("--dry-run", action="store_true", help="Validate inputs and print planned update without writing")
    return parser.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    try:
        args = parse_args(argv)
        component = validate_component(args.component)
        tag = validate_tag(args.tag)
        repository = validate_repository(args.repository or f"{DEFAULT_REPOSITORY_PREFIX}/{component}")
        target_date = validate_date_arg(args.date)
        sheet_title = args.sheet.strip()
        if not sheet_title:
            raise ValueError("--sheet must not be empty")
        result = update_sheet(
            spreadsheet_token=args.spreadsheet_token.strip(),
            sheet_title=sheet_title,
            component=component,
            repository=repository,
            tag=tag,
            target_date=target_date,
            config_path=Path(args.config).expanduser(),
            dry_run=args.dry_run,
        )
    except (ValueError, FileNotFoundError, RuntimeError) as exc:
        print(f"[ERROR] {exc}", file=sys.stderr)
        return 1

    if result["dry_run"]:
        print(
            f"[DRY-RUN] Feishu update: sheet={result['sheet']} date={result['date']} "
            f"component={result['component']} image={result['repository']}:{result['tag']}"
        )
    else:
        print(
            f"[OK] Feishu updated: {result['sheet']}!{result['cell']} "
            f"(component={result['component']}, reused={result['column_reused']}, "
            f"image={result['repository']}:{result['tag']})"
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
