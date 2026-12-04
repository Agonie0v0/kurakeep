FROM python:3.12-slim

WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY app/ ./

ENV RINSE_CONFIG_DIR=/config \
    WEB_PASSWORD=rinse \
    PYTHONUNBUFFERED=1

VOLUME /config
EXPOSE 8080

CMD ["uvicorn", "web:app", "--host", "0.0.0.0", "--port", "8080"]
