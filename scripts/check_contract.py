"""Check the public Water contract and both positive and negative examples."""

import json
from pathlib import Path

from jsonschema import Draft202012Validator, FormatChecker
from openapi_spec_validator import validate

ROOT = Path(__file__).resolve().parents[1]
DOC = ROOT / "doc/external"


def load(path):
    return json.loads(path.read_text(encoding="utf-8"))


def check_assignment_details(operation):
    schema = operation["responses"]["200"]["content"]["application/json"]["schema"]
    validator = Draft202012Validator(schema)
    row = {"record_id": "a", "occurred_at_us": 0, "available_at_us": 0,
           "outcome": "failed", "duration_us": None}
    page = {"publication_id": "p", "dataset": "requests", "page": 1, "has_more": False, "rows": [row]}
    page.update(start_us=0, end_us=10, as_of_us=0, queried_at_us=12)
    validator.validate(page)
    for field in ("start_us", "end_us", "as_of_us", "queried_at_us"):
        incomplete = dict(page)
        del incomplete[field]
        if validator.is_valid(incomplete):
            raise ValueError(f"Missing {field} accepted in detail response")
    link = {"original_module_id": "1", "original_endpoint_id": "2", "status": "missing"}
    event = dict(page, assignment_at_event=True, rows=[dict(row, assignment=link)])
    del event["as_of_us"]
    validator.validate(dict(event, as_of_us=0))
    validator.validate(dict(page, structure_at_us=0, as_of_us=0, rows=event["rows"]))
    missing_evidence = dict(row, assignment=dict(link, status="matched"))
    for invalid in (event, dict(event, structure_at_us=0, as_of_us=0),
                    dict(event, as_of_us=0, rows=[row]), dict(event, as_of_us=0, rows=[missing_evidence])):
        if validator.is_valid(invalid):
            raise ValueError("Invalid assignment clocks or missing evidence in detail response")


def check_assignment_modes(spec):
    for path, item in spec["paths"].items():
        if "/counts/" not in path:
            continue
        schema = item["post"]["requestBody"]["content"]["application/json"]["schema"]
        validator = Draft202012Validator(schema)
        query = {"day": "1970-01-05", "time_zone": "UTC", "assignment_at_event": True}
        if path.endswith("/details"):
            query.update(page=1, page_size=20)
            check_assignment_details(item["post"])
        validator.validate(dict(query, as_of_us=0))
        if validator.is_valid(query) or validator.is_valid(dict(query, structure_at_us=0, as_of_us=0)):
            raise ValueError(f"Invalid event attribution clocks accepted by {path}")


def check():
    spec = load(DOC / "openapi.json")
    validate(spec)
    check_assignment_modes(spec)
    models = spec["components"]["schemas"]

    def validator(name):
        schema = dict(models[name], components=spec["components"])
        return Draft202012Validator(schema, format_checker=FormatChecker())

    validator("PropertyHistoryRequest").validate(load(ROOT / "testdata/lifecycle/property-history.json"))
    members = load(ROOT / "testdata/lifecycle/member-sum.json")
    published = {k: members[k] for k in ("group_id", "membership_at_us", "sample_at_us", "as_of_us")}
    validator("PublishedMemberQuery").validate(published)
    binding = {"dataset": "population", "service": "groups", "path": "/members", "contract": "groups-v1",
               "member_sum": {"measure": "quantity", "unit": "件"}}
    validator("HTTPSourceBinding").validate(binding)
    routing = {"member": "entry", "group": "group", "paths": [["owner"]],
               "edges": [{"from": "entry", "to": "group", "forward": "owner", "inverse": "owned"}]}
    validator("HTTPSourceBinding").validate(dict(binding, member_sum=dict(binding["member_sum"], routing=routing)))
    validator("PublishedMemberQuery").validate(dict(published, relationship_path=["owner"]))
    if validator("PublishedMemberQuery").is_valid(dict(published, relationship_path=[])):
        raise ValueError("Empty relationship path accepted")
    bound = dict(load(DOC / "member-sum-response.json"), origin="published", project_id="demo",
                 publication_id="b32c2e9d-aed0-4cb3-aef5-c67e86d3e721", dataset="population",
                 service="groups", contract="groups-v1", binding_digest="b" * 64,
                 binding_id="b32c2e9d-aed0-4cb3-aef5-c67e86d3e722")
    validator("PublishedMemberSum").validate(bound)
    validator("MemberSumRequest").validate(members)
    validator("MemberSumResponse").validate(load(DOC / "member-sum-response.json"))
    facts = load(ROOT / "testdata/lifecycle/facts-request.json")
    timeline = load(ROOT / "testdata/lifecycle/request.json")
    validator("ObservationRequest").validate(facts)
    prices = load(ROOT / "testdata/lifecycle/price-observations.json")
    validator("ObservationRequest").validate(prices)
    stock = load(ROOT / "testdata/lifecycle/stock-observations.json")
    validator("ObservationRequest").validate(stock)
    categories = load(ROOT / "testdata/lifecycle/category-observations.json")
    validator("ObservationRequest").validate(categories)
    moves = load(ROOT / "testdata/lifecycle/category-changes.json")
    validator("EvolutionRequest").validate(moves)
    validator("TimelineRequest").validate(timeline)
    snapshots = load(ROOT / "testdata/lifecycle/listing-snapshots.json")
    validator("TimelineRequest").validate(snapshots)
    validator("EvolutionRequest").validate(load(ROOT / "testdata/lifecycle/listing-changes.json"))
    evolution = load(ROOT / "testdata/lifecycle/evolution.json")
    validator("EvolutionRequest").validate(evolution)
    sourced = {k: v for k, v in evolution.items() if k not in ("changes", "definition")}
    sourced.update(publication="b32c2e9d-aed0-4cb3-aef5-c67e86d3e824", source="changes")
    validator("EvolutionRequest").validate(sourced)
    validator("EvolutionResult").validate(load(DOC / "evolution-response.json"))
    validator("ObservationResponse").validate(load(DOC / "queries-response.json"))
    validator("History").validate(load(DOC / "timeline-response.json"))
    item, relation, *_ = facts["facts"]
    receipt = {"run_id": "example"}
    validator("RunReceipt").validate(receipt)
    result = load(DOC / "evolution-response.json")
    validator("EvolutionRun").validate(dict(receipt, state="succeeded", result=result))
    validator("EvolutionRun").validate(dict(receipt, state="failed", problem={"code": "broken_chain"}))
    for state in ("queued", "running", "cancelled", "timed_out"):
        validator("EvolutionRun").validate(dict(receipt, state=state))
    invalid = [
        ("PublishedMemberQuery", dict(published, samples=[])),
        ("PublishedMemberSum", dict(bound, origin="caller")),
        ("HTTPSourceBinding", dict(binding, member_sum={"measure": "quantity"})),
        ("MemberSumRequest", dict(members, relations_complete=None)),
        ("MemberLink", dict(members["links"][0], retracted=True)),
        ("MemberSample", dict(members["samples"][0], value=1)),
        ("RunReceipt", dict(receipt, state="running")),
        ("EvolutionRun", dict(receipt, state="failed")),
        ("EvolutionRun", dict(receipt, state="timed_out", problem={"code": "late"})),
        ("EvolutionRun", dict(receipt, state="succeeded")),
        ("EvolutionRun", dict(receipt, state="cancelled", result=result)),
        ("EvolutionRun", dict(receipt, state="failed", result=result)),
        ("EvolutionRequest", dict(sourced, changes=[])),
        ("EvolutionRequest", dict(evolution, source="changes")),
        ("EvolutionRequest", {k: v for k, v in sourced.items() if k != "source"}),
        ("EvolutionRequest", snapshots),
        ("EvolutionRequest", prices),
        ("EvolutionRequest", stock),
        ("EvolutionRequest", categories),
        ("ObservationRequest", moves),
        ("EvolutionRequest", dict(evolution, changes=[{"snapshot": True}])),
        ("Fact", dict(item, target=relation["target"])),
        ("Fact", dict(item, retracted=True)),
        ("Fact", dict(item, revision=0)),
        (
            "TimelineRequest",
            dict(timeline, publication="00000000-0000-0000-0000-000000000001"),
        ),
    ]
    for name, example in invalid:
        if validator(name).is_valid(example):
            raise ValueError(f"Unexpected acceptance of invalid {name}")


if __name__ == "__main__":
    check()
