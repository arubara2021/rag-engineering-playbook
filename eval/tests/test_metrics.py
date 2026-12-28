from rag_eval.metrics import expected_match, summarize


def test_expected_match_checks_claims_and_answer():
    assert expected_match("The SLA is 99.95 percent.", [], ["99.95"])
    assert expected_match("See claim.", ["covers 15 minutes"], ["15 minutes"])
    assert not expected_match("No match here.", ["nothing"], ["99.95"])


def test_summarize_computes_faithfulness_and_coverage():
    results = [
        {
            "passed": True,
            "abstention": False,
            "claims": [
                {"verdict": "entailed", "citations": [{"chunk_id": "c1"}]},
            ],
        },
        {
            "passed": False,
            "abstention": True,
            "claims": [],
        },
    ]
    metrics = summarize(results)
    assert metrics["recall_at_k"] == 0.5
    assert metrics["faithfulness"] == 1.0
    assert metrics["citation_coverage"] == 0.5
    assert metrics["abstention_rate"] == 0.5
