from fastapi.testclient import TestClient

from rag_contracts.text import content_tokens, tokenize
from rag_ml.api import app

client = TestClient(app)


def test_tokenizer_drops_sentence_periods_and_normalizes_plurals():
    assert tokenize("SOC 2 certification. SAML 2.0. Next") == [
        "soc",
        "2",
        "certification",
        "saml",
        "2.0",
        "next",
    ]
    assert content_tokens("What certifications does Acme Cloud hold?") == [
        "certification",
        "acme",
        "cloud",
        "hold",
    ]
    assert content_tokens("Access business regions SLA holds") == [
        "access",
        "business",
        "region",
        "sla",
        "hold",
    ]


def test_embed_is_deterministic_and_normalized():
    first = client.post("/v1/embed", json={"tenant_id": "t1", "texts": ["hello world"]}).json()
    second = client.post("/v1/embed", json={"tenant_id": "t1", "texts": ["hello world"]}).json()
    assert first == second
    vector = first["vectors"][0]
    assert len(vector) == 256
    norm = sum(value * value for value in vector) ** 0.5
    assert abs(norm - 1.0) < 1e-3


def test_embed_similar_texts_have_positive_similarity():
    vectors = client.post(
        "/v1/embed",
        json={"tenant_id": "t1", "texts": ["uptime sla is 99.95 percent", "what is the uptime sla"]},
    ).json()["vectors"]
    dot = sum(a * b for a, b in zip(vectors[0], vectors[1], strict=True))
    assert dot > 0.2


def test_sparse_vector_is_identifier_preserving():
    response = client.post("/v1/sparse", json={"texts": ["Section 4.2(b) ERR_0x8007"]}).json()
    vector = response["vectors"][0]
    assert len(vector["indices"]) == len(vector["values"]) > 0
    assert max(vector["values"]) == 1.0


def test_rerank_prefers_relevant_document():
    response = client.post(
        "/v1/rerank",
        json={
            "query": "what is the uptime sla",
            "documents": [
                {"id": "a", "text": "The uptime SLA is 99.95 percent."},
                {"id": "b", "text": "Invoices are due within thirty days."},
            ],
        },
    ).json()
    assert response["scores"][0] > response["scores"][1]


def test_rerank_prefers_passages_with_query_phrases():
    response = client.post(
        "/v1/rerank",
        json={
            "query": "What data residency regions are available?",
            "documents": [
                {
                    "id": "phrase",
                    "text": "Customers may choose data residency in the European Union region.",
                },
                {
                    "id": "scattered",
                    "text": "Customer data is stored in the billing region selected at signup. Support is available by email.",
                },
            ],
        },
    ).json()
    assert response["scores"][0] > response["scores"][1]


def test_nli_entails_identical_claim():
    response = client.post(
        "/v1/nli",
        json={"premise": "The uptime SLA is 99.95 percent.", "hypothesis": "The uptime SLA is 99.95 percent."},
    ).json()
    assert response["verdict"] == "entailed"
    assert response["score"] == 1.0


def test_parse_route_detects_table():
    response = client.post(
        "/v1/parse-route",
        json={"text": "| Plan | Price |\n|---|---|\n| Pro | $499 |"},
    ).json()
    assert response["modality"] == "table_heavy"
