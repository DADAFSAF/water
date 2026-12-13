"""Check the public Water contract and both positive and negative examples."""

import json
from pathlib import Path

from jsonschema import Draft202012Validator, FormatChecker
from openapi_spec_validator import validate

ROOT = Path(__file__).resolve().parents[1]
DOC = ROOT / "doc/external"


def load(path):
    return json.loads(path.read_text(encoding="utf-8"))


def check():
    spec = load(DOC / "openapi.json")
    validate(spec)
    models = spec["components"]["schemas"]

    def validator(name):
        schema = dict(models[name], components=spec["components"])
        return Draft202012Validator(schema, format_checker=FormatChecker())

    facts = load(ROOT / "testdata/lifecycle/facts-request.json")
    timeline = load(ROOT / "testdata/lifecycle/request.json")
    validator("ObservationRequest").validate(facts)
    validator("TimelineRequest").validate(timeline)
    validator("ObservationResponse").validate(load(DOC / "queries-response.json"))
    validator("History").validate(load(DOC / "timeline-response.json"))
    item, relation, *_ = facts["facts"]
    invalid = [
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
