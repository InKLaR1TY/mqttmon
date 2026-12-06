@echo off
chcp 65001 >nul
cd /d "%~dp0"
where py >nul 2>nul
if %errorlevel%==0 (set PY=py -3) else (set PY=python)
if not exist ".venv\Scripts\python.exe" (
    echo Создаю виртуальное окружение...
    %PY% -m venv .venv
    if errorlevel 1 goto fail
)
".venv\Scripts\python.exe" -c "import paho.mqtt.client" >nul 2>nul
if errorlevel 1 (
    echo Устанавливаю зависимости...
    ".venv\Scripts\python.exe" -m pip install -r requirements.txt
    if errorlevel 1 goto fail
)
".venv\Scripts\python.exe" sensor_simulator.py
if errorlevel 1 goto fail
exit /b 0
:fail
echo.
echo Не удалось запустить симулятор. Нужен Python 3.10+ с tkinter ^(python.org^).
pause
exit /b 1
