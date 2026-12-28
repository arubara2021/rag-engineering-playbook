# syntax=docker/dockerfile:1.7
# Python plane image: ML model service (fakes) + ingestion API.
# Serves ml-api on 8085 by default; compose overrides the command for ingestion-api.
FROM python:3.12-slim

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PIP_NO_CACHE_DIR=1

RUN pip install --no-cache-dir "uv>=0.9"

WORKDIR /app

# Install locked runtime dependencies into /app/.venv first for layer caching.
COPY pyproject.toml uv.lock ./
RUN uv sync --frozen --no-dev --no-install-project

ENV PATH="/app/.venv/bin:${PATH}" \
    PYTHONPATH="/app/contracts/python:/app/ml/src:/app/ingestion/src:/app/eval/src"

COPY contracts/python contracts/python
COPY ml/src ml/src
COPY ingestion/src ingestion/src
COPY eval/src eval/src
COPY eval/golden eval/golden

RUN useradd --create-home --uid 10001 app \
    && mkdir -p /app/data \
    && chown -R app:app /app
USER app

EXPOSE 8084 8085

CMD ["uvicorn", "rag_ml.api:app", "--host", "0.0.0.0", "--port", "8085"]
