"""Проверка двух прогонов интеграционных тестов по событиям go test -json."""

import json
import sys


def main():
    passes = dict.fromkeys((
        "TestMySQLSessions",
        "TestMySQLOffers",
        "TestMySQLOffers/revealed",
        "TestMySQLOffers/finished",
        "TestMySQLOffers/damaged",
        "TestMySQLOffers/revealed/ReplacedSession",
        "TestMySQLOffers/revealed/ChosenQuote",
        "TestMySQLOffers/revealed/ConcurrentRestartDuringSearch",
        "TestMySQLOffers/finished/ReplacedSession",
        "TestMySQLOffers/finished/ChosenQuote",
        "TestMySQLAvailability",
        "TestMySQLAnswer",
        "TestMySQLAnswerFinish",
        "TestMySQLAnswerFinish/concurrent",
        "TestMySQLAnswerFinish/answer_first",
        "TestMySQLAnswerFinish/finish_first",
    ), 0)
    failed = False
    for line in sys.stdin:
        try:
            event = json.loads(line)
            action, name = event["Action"], event.get("Test")
        except (ValueError, KeyError, TypeError):
            sys.exit("::error::Некорректное событие go test -json")
        # Вывод Go и произвольные имена подтестов могут содержать данные сессии.
        if action in ("fail", "skip"):
            failed = True
            print(f"::error::{action.upper()}: {name if name in passes else 'go test'}")
        elif action == "pass" and name in passes:
            passes[name] += 1
            print(f"PASS: {name}")

    for name, count in passes.items():
        if count != 2:
            print(f"::error::Ожидались два успешных запуска {name}, получено {count}")
            failed = True
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
