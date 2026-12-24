"""Собрать спецификацию Yandex API Gateway вне рабочей копии."""

import os
from pathlib import Path
import re
from string import Template


def render(host, token, trip_key):
    if not re.fullmatch(r"[A-Za-z0-9.-]+", host) or host.lower().rstrip(".") == "nomads.devs.li":
        raise ValueError("Требуется отдельное DNS-имя ВМ")
    if token == trip_key or not all(re.fullmatch(r"[0-9a-f]{64}", k) for k in (token, trip_key)):
        raise ValueError("Для HTTP и WSS нужны разные ключи по 32 байта в hex")
    directory = Path(__file__).resolve().parent
    http = (directory / "gateway.yaml.in").read_text(encoding="utf-8")
    template = Template((directory / "trip-events.yaml.in").read_text(encoding="utf-8"))
    events = "".join(
        template.safe_substitute(EVENT_PATH=path, EVENT_LABEL=label)
        for path, label in (("trip-events", "поездки"), ("staff/access-events", "служебного доступа"))
    )
    marker = "  /{path+}:"
    if http.count(marker) != 1:
        raise ValueError("Не найден единственный общий маршрут HTTP")
    spec = http.replace(marker, events.rstrip() + "\n" + marker)
    return Template(spec).substitute(ORIGIN_HOST=host, GATEWAY_TOKEN=token, TRIP_GATEWAY_KEY=trip_key)


if __name__ == "__main__":
    output = Path(os.environ["SECRETS_DIR"]).resolve() / "gateway.local.yaml"
    if output.is_relative_to(Path(__file__).resolve().parents[1]):
        raise SystemExit("SECRETS_DIR должен быть вне репозитория")
    spec = render(os.environ["ORIGIN_HOST"], os.environ["GATEWAY_TOKEN"], os.environ["TRIP_GATEWAY_KEY"])
    os.umask(0o077)
    with output.open("x", encoding="utf-8", newline="\n") as stream:
        stream.write(spec)
