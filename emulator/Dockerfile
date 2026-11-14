FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY sensor_emulator.py scenarios.py ./
RUN useradd --uid 10001 --no-create-home emulator
USER 10001
ENTRYPOINT ["python", "-u", "sensor_emulator.py"]
