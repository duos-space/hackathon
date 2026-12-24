# /// script
# requires-python = ">=3.10"
# dependencies = ["PyYAML==6.0.3", "jsonschema==4.25.1", "rfc3339-validator==0.1.4"]
# ///
"""Проверка общих данных без запуска Go, React и MySQL."""

from collections import Counter
from copy import deepcopy
from datetime import date, datetime
from decimal import Decimal
import json
from pathlib import Path
import re
import unittest

from jsonschema import Draft4Validator, FormatChecker, ValidationError
from referencing import Registry
from referencing.jsonschema import DRAFT4
import yaml
from jsonschema.validators import extend


ROOT = Path(__file__).resolve().parent
SPEC = yaml.safe_load((ROOT / "openapi.yaml").read_text(encoding="utf-8"))
API = "/api/v1/adventure"
GET = SPEC["paths"][API]["get"]
PUT = SPEC["paths"][API + "/search"]["put"]
REVEAL = SPEC["paths"][API + "/reveal"]["post"]
START = SPEC["paths"][API + "/start"]["post"]["responses"]["200"]
COORDINATE_PAIR = re.compile(
    r"(?:^|[^\d.])(\d{1,3}[.,]\d+)(?:\s*°)?(?:\s*[NS])?(?:\s*[,;]\s*|\s+)(?:y\s*=\s*)?[+−-]?\d{1,3}[.,]\d+",
    re.IGNORECASE,
)
LABELED_COORDINATE = re.compile(
    r"(?:широта|долгота|координаты)\s*[:=]?\s*[+−-]?\d{1,3}[.,]\d+|"
    r"\d{1,3}[.,]\d+\s*°?\s*(?:[сю]\.?\s*ш|[вз]\.?\s*д)(?![^\W\d_])", re.IGNORECASE
)
SHORT_DATE = r"(?a:\d{1,2}\.\d{2}\b)"
DATE_LABEL = re.compile(r"(?<![^\W\d_])(?:(?:даты|дни)(?:\s+[^\W\d_]+)?|ярмарка)\s*:?\s*$", re.IGNORECASE)
DATE_LIST = re.compile(rf"{SHORT_DATE}(?:,\s*{SHORT_DATE})+(?:\s+и\s+{SHORT_DATE})?", re.IGNORECASE)


def has_coordinates(text):
    if LABELED_COORDINATE.search(text):
        return True
    while pair := COORDINATE_PAIR.search(text):
        # Числа могут быть датами, только если список начинается с первого числа пары.
        first = pair.start(1)
        dates = DATE_LIST.match(text, first)
        if not dates or ("и" not in dates[0].lower() and not DATE_LABEL.search(text[:first])):
            return True
        for item in re.findall(SHORT_DATE, dates[0]):
            day, month = map(int, item.split("."))
            try:
                date(2000, month, day)  # Без года допускаем 29 февраля.
            except ValueError:
                return True
        text = text[dates.end():]
    return False


def media(body):
    if "$ref" in body:
        body = SPEC["components"]["responses"][body["$ref"].split("/")[-1]]
    return body["content"]["application/json"]


def fixture(body, name):
    path = ROOT / media(body)["examples"][name]["externalValue"]
    return json.loads(path.read_text(encoding="utf-8"))


def exact_multiple(validator, divisor, value, schema):
    # Деление float на 0.01 может давать дробный остаток у целого числа копеек.
    if validator.is_type(value, "number"):
        yield from Draft4Validator.VALIDATORS["multipleOf"](
            validator, Decimal(str(divisor)), Decimal(str(value)), schema)


ContractValidator = extend(Draft4Validator, {"multipleOf": exact_multiple})


def validate(body, value):
    # Используемые ограничения OpenAPI 3.0 совместимы с JSON Schema Draft 4.
    schema = {"components": SPEC["components"], **media(body)["schema"]}
    ContractValidator(schema, format_checker=FormatChecker()).validate(value)


def state(name):
    return fixture(GET["responses"]["200"], name)


def check_state(value):
    validate(GET["responses"]["200"], value)
    if value["stage"] == "offers":
        cities = value["dictionaries"]["cities"]
        forbidden = {city[key].casefold() for city in cities for key in ("id", "label")}
        for offer in value["offers"]:
            price = offer["priceRub"]
            if isinstance(price, str) and not "70368744177664.00" <= price <= "90071992547409.91":
                raise ValueError("Строковая цена вне диапазона точных сумм")
            for text in (offer["offerId"], offer["atmosphere"], *offer["hints"]):
                if any(token in text.casefold() for token in forbidden):
                    raise ValueError("Код или название города в конверте")
                if has_coordinates(text):
                    raise ValueError("Координаты в конверте")
    if "route" not in value:
        return
    points = value["route"]["points"]
    ids = [p["pointId"] for p in points]
    if len(set(ids)) != len(ids):
        raise ValueError("Повтор точки маршрута")
    earned = []
    for index, point in enumerate(points):
        if ("task" in point) != (index < value["position"]):
            raise ValueError("Содержимое точки не соответствует позиции")
        if "task" in point:
            task = point["task"]
            options = task["options"]
            if len({option["id"] for option in options}) != len(options):
                raise ValueError("Повтор ID варианта в задании")
            if (task["attempts"] == 0) != (task["result"] == "unanswered"):
                raise ValueError("Результат не соответствует числу попыток")
            if task["result"] == "correct":
                earned.append(point["pointId"])
    if [card["pointId"] for card in value["passport"]] != earned:
        raise ValueError("Паспорт не соответствует решенным заданиям")
    if "summary" in value and value["summary"] != dict(visitedPointIds=ids, completedCount=len(earned)):
        raise ValueError("Итог не соответствует прохождению")


class Contract(unittest.TestCase):
    def test_command_headers(self):
        header = GET["responses"]["200"]["headers"]["X-Adventure-Generation"]
        parameter = SPEC["components"]["parameters"]["Generation"]
        self.assertTrue(header["required"])
        self.assertEqual(parameter["name"], "X-Adventure-Generation")
        self.assertEqual(parameter["in"], "header")
        self.assertTrue(parameter["required"])
        self.assertEqual(parameter["schema"], header["schema"])
        for path, operations in SPEC["paths"].items():
            for method in ("put", "post"):
                if method in operations:
                    with self.subTest(path=path):
                        operation = operations[method]
                        for name in ("Generation", "Origin", "SecFetchSite"):
                            self.assertIn({"$ref": "#/components/parameters/" + name}, operation["parameters"])
                        self.assertIn("409", operation["responses"])
                        self.assertIn("422", operation["responses"])

    def test_revision_limit(self):
        for body, data in [(GET["responses"]["200"], state("form")),
                           (PUT["requestBody"], fixture(PUT["requestBody"], "search"))]:
            validate(body, dict(data, revision=2**53 - 1))
            with self.assertRaises(ValidationError):
                validate(body, dict(data, revision=2**53))

    def test_states(self):
        for name, command in [
            ("form", "restart"), ("revealed", "reveal"),
            ("travelling", "advance"), ("finished", "finish"),
            *((f"offers-{n}", "search") for n in range(4)),
        ]:
            with self.subTest(name=name):
                value = state(name)
                check_state(value)
                self.assertEqual(value["stage"], name.split("-")[0])
                method = "put" if command == "search" else "post"
                operation = SPEC["paths"][API + "/" + command][method]
                validate(operation["responses"]["200"], value)

        with self.subTest(command="start"):
            started = fixture(START, "started")
            check_state(started)
            validate(START, started)
            trip = state("travelling")
            for bad in [
                trip, dict(started, position=1), dict(started, passport=trip["passport"]),
                dict(started, route=trip["route"]), state("revealed"),
            ]:
                with self.assertRaises(ValidationError):
                    validate(START, bad)
            for command in ("advance", "answer"):
                response = SPEC["paths"][API + "/" + command]["post"]["responses"]["200"]
                validate(response, trip)
                with self.assertRaises(ValidationError):
                    validate(response, started)

        for index, point in enumerate(state("finished")["route"]["points"]):
            trip = state("finished")
            task = trip["route"]["points"][index]["task"]
            with self.subTest(point=point["pointId"], duplicate_option=task["type"]):
                task["options"][1]["id"] = task["options"][0]["id"]
                with self.assertRaisesRegex(ValueError, "Повтор ID"):
                    check_state(trip)

    def test_search(self):
        form = state("form")
        dictionaries = form["dictionaries"]

        def ids(key):
            result = {item["id"] for item in dictionaries[key]}
            self.assertEqual(len(result), len(dictionaries[key]))
            return result

        cities, moods, transports = ids("cities"), ids("moods"), ids("transports")
        self.assertLessEqual(set(dictionaries["originCityIds"]), cities)
        demo = fixture(PUT["requestBody"], "search")
        without_mood = {name: value for name, value in demo.items() if name != "mood"}
        validate(PUT["requestBody"], without_mood)
        validate(PUT["requestBody"], {**demo, "mood": ""})
        with self.assertRaises(ValidationError):
            validate(PUT["requestBody"], {**demo, "mood": None})
        saved = state("offers-3")
        saved["search"]["mood"] = ""
        check_state(saved)
        del saved["search"]["mood"]
        with self.assertRaises(ValidationError):
            check_state(saved)
        for field in ("dateFrom", "dateTo"):
            with self.assertRaises(ValidationError):
                validate(PUT["requestBody"], {**demo, field: "0000-12-24"})
        for field in ("durationDays", "budgetRub", "adults", "children", "maxTravelMinutes"):
            validate(PUT["requestBody"], {**demo, field: 2**53 - 1})
            with self.assertRaises(ValidationError):
                validate(PUT["requestBody"], {**demo, field: 2**53})
        self.assertEqual(demo, dict(state("offers-3")["search"], revision=form["revision"]))
        self.assertEqual(state("offers-3")["revision"], demo["revision"] + 1)
        for count in range(4):
            value = state(f"offers-{count}")
            check_state(value)
            self.assertEqual(value["dictionaries"], dictionaries)
            search = value["search"]
            validate(PUT["requestBody"], dict(search, revision=value["revision"] - 1))
            self.assertIn(search["originCityId"], dictionaries["originCityIds"])
            self.assertLessEqual(set(search["excludedCityIds"] + search["visitedCityIds"]), cities)
            self.assertIn(search["mood"], moods)
            self.assertIn(search["transport"], transports)
            window = date.fromisoformat(search["dateTo"]) - date.fromisoformat(search["dateFrom"])
            self.assertLessEqual(search["durationDays"], window.days + 1)
            offers = value["offers"]
            self.assertEqual(len(offers), count)
            self.assertEqual(len({o["offerId"] for o in offers}), count)
            for offer in offers:
                self.assertLessEqual(Decimal(str(offer["priceRub"])), search["budgetRub"])
                self.assertLessEqual(offer["travelMinutes"], search["maxTravelMinutes"])

    def test_exact_prices(self):
        page = state("offers-1")
        page["search"]["budgetRub"] = 90071992547410
        for price in [0.01, 2.55, 35184372088832.02, "70368744177664.00", "90071992547409.90", "90071992547409.91"]:
            page["offers"][0]["priceRub"] = price
            check_state(page)
        for price in [-1, 0, 0.001, 1.005, 2**46, "5999", "70368744177663.99", "90071992547409.92"]:
            page["offers"][0]["priceRub"] = price
            with self.subTest(price=price), self.assertRaises((ValueError, ValidationError)):
                check_state(page)

    def test_restore_empty_offers(self):
        restored = state("offers-0")
        retry = dict(restored["search"], revision=restored["revision"])
        retry["budgetRub"] += 1
        validate(PUT["requestBody"], retry)
        updated = state("offers-1")
        self.assertEqual(updated["revision"], retry.pop("revision") + 1)
        self.assertEqual(updated["search"], retry)
        self.assertEqual(updated["offers"][0]["priceRub"], retry["budgetRub"])

    def test_same_trip(self):
        revealed, travelling, finished = map(state, ["revealed", "travelling", "finished"])
        offers = state("offers-3")
        request = fixture(REVEAL["requestBody"], "reveal")
        validate(REVEAL["requestBody"], request)
        self.assertEqual(request["revision"], offers["revision"])
        self.assertEqual(request["offerId"], offers["offers"][0]["offerId"])
        self.assertEqual(fixture(REVEAL["responses"]["200"], "revealed"), revealed)
        self.assertEqual(revealed["revision"], request["revision"] + 1)
        self.assertEqual(revealed["route"]["destination"], "Ярославль")
        self.assertEqual(fixture(START, "started"),
                         dict(revealed, stage="travelling", revision=revealed["revision"] + 1))
        for value in travelling, finished:
            route = deepcopy(value["route"])
            for point in route["points"]:
                point.pop("story", None)
                point.pop("task", None)
            self.assertEqual(route, revealed["route"])
        points = finished["route"]["points"]
        self.assertEqual(points[:travelling["position"]], travelling["route"]["points"][:travelling["position"]])
        self.assertEqual({p["task"]["type"] for p in points}, {"single", "multiple", "order"})
        self.assertTrue(0 < len(finished["passport"]) < 5)

    def test_errors(self):
        for name in ["401", "409-revision", "409-action", "422", "503"]:
            body = PUT["responses"][name[:3]]
            error = fixture(body, name)
            validate(body, error)
            with self.assertRaises(ValidationError):
                validate(body, dict(error, code="unavailable" if name != "503" else "validation_error"))

    def test_offer_dates(self):
        value = state("offers-3")
        for text in (
            "Дни ярмарки 24.12, 25.12 и 26.12",
            "Дни ярмарки 24.12, 25.12. Даты показа 1.01, 2.01",
            "Ярмарка 24.12, 25.12.",
            "Даты: 29.02, 1.03",
        ):
            with self.subTest(text=text):
                value["offers"][0]["hints"] = [text]
                check_state(value)

    def test_reject_leaks(self):
        for field in ("offerId", "atmosphere", "hints"):
            for token in ("YaroSlavl", "ярославль"):
                with self.subTest(field=field, token=token):
                    value = state("offers-3")
                    offer = value["offers"][0]
                    if field == "hints":
                        offer[field][-1] += " " + token
                    else:
                        offer[field] += token
                    with self.assertRaisesRegex(ValueError, "города"):
                        check_state(value)

        for field, text in (
            ("hints", "У реки (57.6261, 39.8845)"),
            ("atmosphere", "Парк 0,45; 0,65"),
            ("hints", "Широта 57.6261, долгота 39.8845"),
            ("atmosphere", "57.6261° с. ш., 39.8845° в. д."),
            ("hints", "Дни ярмарки 24.12, 25.12 и 26.12. Место 57.6261, 39.8845"),
            ("atmosphere", "Координаты 24.12, 25.12"),
            ("offerId", "57.6261 СШ 39.8845 ВД"),
            ("hints", "24.12, 25.12"),
            ("hints", "Даты 31.02, 25.12"),
            ("hints", "Даты 24.12, 25.1234"),
            ("hints", "Координаты 24.12, 25.12 и 26.12"),
            ("hints", "Место 57.6261, 24.12, 25.12 и 26.12"),
        ):
            with self.subTest(field=field, text=text):
                value = state("offers-3")
                value["offers"][0][field] = ["Снег", text] if field == "hints" else text
                with self.assertRaisesRegex(ValueError, "Координаты"):
                    check_state(value)

        trip = state("travelling")
        points = trip["route"]["points"]
        points[3].update(story=points[0]["story"], task=points[0]["task"])
        with self.assertRaisesRegex(ValueError, "позиции"):
            check_state(trip)
        leaked = state("finished")
        leaked["route"]["points"][0]["task"]["answerIds"] = ["a"]
        for bad in [
            leaked,
            dict(state("offers-3"), route=state("revealed")["route"]),
            dict(state("travelling"), summary=state("finished")["summary"]),
            dict(state("form"), route=None),
            dict(state("offers-0"), search=None),
            dict(state("offers-0"), search=dict(state("offers-0")["search"], revision=0)),
        ]:
            with self.subTest(stage=bad["stage"]), self.assertRaises(ValidationError):
                check_state(bad)


MVP = yaml.safe_load((ROOT / "mvp.yaml").read_text(encoding="utf-8"))
PATHS = MVP["paths"]
ORDER = "/api/v1/orders/{orderId}"
MESSAGES = MVP["x-websocket"]["messages"]
# Разрешаем ссылки на игру локально, без загрузки схем из сети.
GAME_SCHEMAS = Registry().with_resource("./openapi.yaml", DRAFT4.create_resource(SPEC))


def sample(name):
    return json.loads((ROOT / "fixtures" / "mvp" / f"{name}.json").read_text(encoding="utf-8"))


def check_mvp(schema, value):
    root = {"components": MVP["components"], **schema}
    Draft4Validator(root, registry=GAME_SCHEMAS, format_checker=FormatChecker()).validate(value)


def check_payment(payment, approval):
    if (payment["quoteVersion"] != approval["quoteVersion"]
            or payment["amountKopecks"] != approval["totalKopecks"]
            or payment["currency"] != approval["currency"]):
        raise ValueError("Платеж не соответствует подтвержденному расчету")


def allocate(amount, bases):
    """Наибольшие остатки с точным сравнением без дробных копеек."""
    weights = bases if sum(bases.values()) else dict.fromkeys(bases, 1)
    denominator = sum(weights.values())
    parts = {sid: divmod(amount * weight, denominator) for sid, weight in weights.items()}
    shares = {sid: whole for sid, (whole, _) in parts.items()}
    priority = sorted(parts, key=lambda sid: (-parts[sid][1], sid))
    for sid in priority[:amount - sum(shares.values())]:
        shares[sid] += 1
    return shares


def allocate_discount(amount, bases, totals):
    """Доли общей скидки за все раунды, включая нули для исчерпанных услуг."""
    shares = dict.fromkeys(bases, 0)
    while amount > 0:
        active = {sid: base for sid, base in bases.items() if totals[sid] > shares[sid]}
        if not active:
            raise ValueError("Общая скидка превышает остаток стоимости услуг")
        for sid, part in allocate(amount, active).items():
            applied = min(part, totals[sid] - shares[sid])
            shares[sid] += applied
            amount -= applied
    return shares


def check_quote(quote):
    bases = {line["serviceId"]: line["baseKopecks"] for line in quote["lines"]}
    if len(bases) != len(quote["lines"]):
        raise ValueError("Повтор строки расчета")
    totals = bases.copy()
    adjustments = quote["adjustments"]
    if len({fee["id"] for fee in adjustments}) != len(adjustments):
        raise ValueError("Повтор идентификатора начисления")

    def priority(fee):
        # Сначала все сборы, затем индивидуальные скидки, затем общие по ID.
        return fee["kind"] == "discount", "serviceId" not in fee, fee["id"]

    for fee in sorted(adjustments, key=priority):
        discount = fee["kind"] == "discount"
        if "serviceId" in fee and (fee["shares"] or fee["serviceId"] not in bases):
            raise ValueError("Некорректное начисление услуги")
        if fee["included"]:
            if discount or fee["shares"]:
                raise ValueError("Включенное начисление не допускает скидку или доли")
            continue
        if "serviceId" in fee:
            shares = {fee["serviceId"]: fee["amountKopecks"]}
        else:
            shares = (allocate_discount(fee["amountKopecks"], bases, totals) if discount
                      else allocate(fee["amountKopecks"], bases))
            actual = {s["serviceId"]: s["amountKopecks"] for s in fee["shares"]}
            if len(actual) != len(fee["shares"]) or actual != shares:
                raise ValueError("Неверные доли общего начисления")
        for sid, amount in shares.items():
            totals[sid] += -amount if discount else amount
            if totals[sid] < 0:
                raise ValueError("Индивидуальная скидка превышает стоимость услуги")
    if (totals != {line["serviceId"]: line["totalKopecks"] for line in quote["lines"]}
            or sum(totals.values()) != quote["totalKopecks"]):
        raise ValueError("Итоги строк не соответствуют начислениям")
    if quote["totalKopecks"] < 1:
        raise ValueError("Итог заказа меньше одной копейки")
    return totals


def check_settlement(order, paid_quote):
    quote, payment = order["quote"], order["payment"]
    totals = check_quote(quote)
    if quote != paid_quote or order["acceptedVersion"] != paid_quote["version"]:
        raise ValueError("Изменился оплаченный расчет")
    approval = sample("approve")
    check_payment(payment, approval)
    if (payment["paymentId"] != sample("payment")["paymentId"]
            or payment["quoteVersion"] != quote["version"]
            or payment["currency"] != quote["currency"]
            or payment["amountKopecks"] != quote["totalKopecks"]
            or order["paidKopecks"] != payment["amountKopecks"]):
        raise ValueError("Оплата не соответствует заказу")
    statuses = {s["serviceId"]: s["status"] for s in order["services"]}
    if len(statuses) != len(order["services"]) or statuses.keys() != totals.keys():
        raise ValueError("Набор услуг не соответствует расчету")
    for service in order["services"]:
        details = service["details"]
        if service["status"] == "cancelled" and (
                {"bookingNumber", "ticketNumber"} & details.keys()
                or any(leg["status"] != "cancelled" for leg in details.get("segments", []))):
            raise ValueError("Номер или действующий участок отмененной услуги")
    for doc in order["documents"]:
        if statuses.get(doc["serviceId"]) not in ("issued", "booked"):
            raise ValueError("Документ неподтвержденной услуги")
    refunded = set()
    refund_ids = set()
    for refund in order["refunds"]:
        ids = refund["serviceIds"]
        if (refund["paymentId"] != payment["paymentId"] or refund["status"] != "confirmed"
                or refund["refundId"] in refund_ids or len(ids) != len(set(ids))
                or not refunded.isdisjoint(ids) or not set(ids) <= totals.keys()
                or any(totals[i] == 0 for i in ids)
                or not ids or refund["amountKopecks"] != sum(totals[i] for i in ids)):
            raise ValueError("Возврат не соответствует оплаченным строкам")
        refund_ids.add(refund["refundId"])
        refunded.update(ids)
    cancelled = {sid for sid, amount in totals.items() if amount > 0 and statuses[sid] == "cancelled"}
    if cancelled != refunded:
        raise ValueError("Возврат не соответствует отмененным услугам")
    if (order["refundedKopecks"] != sum(totals[i] for i in refunded)
            or order["balanceKopecks"] != order["paidKopecks"] - order["refundedKopecks"]):
        raise ValueError("Остаток не соответствует возвратам")
    check_settled_status(order)


def check_settled_status(order):
    """Состояние до старта после подтверждения всех запрошенных возвратов."""
    expected_payment = "confirmed"
    if order["refunds"]:
        expected_payment = "refunded" if order["balanceKopecks"] == 0 else "partially_refunded"
    if order["payment"]["status"] != expected_payment:
        raise ValueError("Статус платежа не соответствует оплате и возвратам")

    active = [s for s in order["services"] if s["status"] != "cancelled"]
    complete = all(s["status"] == ("booked" if "nights" in s["details"] else "issued")
                   for s in active)
    expected_status = "complete" if complete else "partial"
    if not active:
        expected_status = "cancelled"
    statuses = [h["status"] for h in order["history"] if "serviceId" not in h]
    if order["status"] != expected_status or statuses[-1:] != [expected_status]:
        raise ValueError("Статус заказа не соответствует услугам или истории")

    game = next((s for s in order["services"] if s["serviceId"] == order["gameServiceId"]), None)
    if game is None or "segments" not in game["details"]:
        raise ValueError("Отсутствует билет на игровой поезд")
    ticket = game["status"] == "issued"
    if ticket and not any(leg["segmentId"] == order["gameSegmentId"] and leg["status"] == "issued"
                          for leg in game["details"]["segments"]):
        raise ValueError("Отсутствует действующий билет на игровой поезд")
    gate = order["readiness"]
    ready = ticket and complete and all(s["verification"] == "valid" for s in active)
    can_start = ready and gate["boarding"] in ("event", "schedule")
    if (gate["canStart"] != can_start or (not gate["reasons"]) != can_start
            or (not ticket and (gate["boarding"] != "closed" or "game_ticket_invalid" not in gate["reasons"]))):
        raise ValueError("Готовность к старту не соответствует услугам или посадке")


def check_consents(order):
    expected = sample("consents")["consents"]
    records = order["consents"]
    fields = ("travellerId", "demoProfileId", "policyVersion", "authority")
    owner = sample("session")["accountId"]
    for key in ("travellerId", "demoProfileId"):
        if len({c[key] for c in records}) != len(records):
            raise ValueError("Повтор пассажира в согласиях")
    for record, request, passenger in zip(records, expected, order["passengers"], strict=True):
        if (record["grantedBy"] != owner or record["passengerId"] != passenger["passengerId"]
                or any(record[key] != request[key] for key in fields)):
            raise ValueError("Согласие не соответствует запросу или пассажиру")


def check_notifications(order):
    # В общих данных выписка билетов и открытие документов дают по одному событию на группу.
    # После отмены или успешного повтора услуга уже не в waiting, но событие сохраняется.
    waited = {s["serviceId"] for s in order["services"] if s["status"] == "waiting" or s["retries"] > 0}
    recorded = [h.get("serviceId") for h in order["history"] if h["status"] == "waiting"]
    if Counter(recorded) != Counter(waited):
        raise ValueError("Неполная или неверная история ожидания услуг")
    expected = Counter(["payment", "issue", "document", "boarding"])
    if any(s.get("caseId") for s in order["services"]):
        expected["support"] = 1
    if order["refunds"]:
        expected.update(("cancellation", "refund"))
    events = order["notifications"]
    notified = Counter(e.get("serviceId") for e in events if e["kind"] == "waiting")
    if (len({e["eventId"] for e in events}) != len(events)
            or notified != Counter(waited)
            or Counter(e["kind"] for e in events if e["kind"] != "waiting") != expected):
        raise ValueError("Неполная история уведомлений или повтор события")


def check_paid_order(order):
    """Согласованность трех оплаченных снимков до старта, после сверки возвратов."""
    passengers = {p["passengerId"] for p in order["passengers"]}
    services = {s["serviceId"]: s for s in order["services"]}
    if len(services) != len(order["services"]) or len(passengers) != len(order["passengers"]):
        raise ValueError("Повтор услуги или пассажира")
    check_consents(order)
    check_settlement(order, sample("ready")["quote"])
    base = {line["serviceId"]: line["baseKopecks"] for line in order["quote"]["lines"]}
    participants = {}
    for sid, service in services.items():
        details = service["details"]
        if "nights" in details:
            nights = details["nights"]
            if len({(n["room"], n["date"]) for n in nights}) != len(nights):
                raise ValueError("Повтор ночи одного номера")
            if sum(n["rateKopecks"] for n in nights) != base[sid]:
                raise ValueError("Стоимость ночей не совпадает с тарифом")
            participants[sid] = set(details["guestIds"])
        else:
            participants[sid] = {details["passengerId"]}
        if not participants[sid] <= passengers:
            raise ValueError("Услуга для неизвестного пассажира")

    for doc in order["documents"]:
        if doc["passengerId"] not in participants.get(doc["serviceId"], set()):
            raise ValueError("Документ не принадлежит пассажиру услуги")

    game = services[order["gameServiceId"]]
    legs = [seg for seg in game["details"].get("segments", [])
            if seg["segmentId"] == order["gameSegmentId"]]
    outbound = sample("itinerary")["legs"][0]
    if (game["status"] != "issued" or len(legs) != 1
            or any(legs[0][key] != value for key, value in outbound.items())
            or legs[0]["transport"] != "train" or legs[0]["status"] != "issued"):
        raise ValueError("Отсутствует действующий билет на игровой поезд")
    check_notifications(order)


class MVPContract(unittest.TestCase):
    def test_shared_examples(self):
        examples = set()

        def walk(node):
            if not isinstance(node, dict):
                return
            if "examples" in node:
                for name, link in node["examples"].items():
                    with self.subTest(name=name):
                        self.assertEqual(link["externalValue"], f"./fixtures/mvp/{name}.json")
                        check_mvp(node["schema"], sample(name))
                        examples.add(name)
            for child in node.values():
                walk(child)

        walk(MVP)
        self.assertEqual(examples, {p.stem for p in (ROOT / "fixtures/mvp").glob("*.json")})

    def test_account_boundary(self):
        self.assertEqual(MVP["security"], [{"account": []}])
        for path, methods in PATHS.items():
            for method, op in methods.items():
                if path == "/api/v1/payments/notifications" and method == "post":
                    self.assertEqual(op["operationId"], "notifyPayment")
                    self.assertEqual(op["security"], [])
                    self.assertNotIn("content", op["responses"]["200"])
                    schema = media(op["requestBody"])["schema"]
                    check_mvp(schema, dict(type="notification", event="refund.succeeded"))
                    with self.assertRaises(ValidationError):
                        check_mvp(schema, dict(type="notification", event="fake"))
                    continue
                if op["operationId"] in ("registerAccount", "login"):
                    continue
                with self.subTest(path=path, method=method):
                    security = op.get("security", MVP["security"])
                    self.assertTrue(security)
                    self.assertIn("401", op["responses"])
                    if path == API:
                        self.assertEqual(security, [{}, {"guest": []}, {"guest": [], "account": []}])
                        continue
                    if path in (API + "/search", API + "/reveal", API + "/peek", API + "/back"):
                        self.assertEqual(security, [{"guest": []}])
                        continue
                    if path in (API + "/restart", API + "/itinerary"):
                        self.assertEqual(security, [{"guest": []}, {"guest": [], "account": []}])
                        if path == API + "/restart":
                            continue
                    elif path in (API + "/start", API + "/advance", API + "/answer", API + "/finish"):
                        self.assertEqual(security, [{"guest": [], "account": []}])
                        continue
                    else:
                        self.assertTrue(all("account" in option for option in security))
                    self.assertEqual(op["responses"]["403"]["$ref"], "#/components/responses/Forbidden")
        forbidden = MVP["components"]["responses"]["Forbidden"]["content"]["application/json"]
        for leak in [dict(sample("forbidden"), orderId="other"), dict(sample("session"), token="test"),
                     dict(sample("ready"), account_session="test")]:
            schema = forbidden["schema"] if "code" in leak else {
                "$ref": "#/components/schemas/" + ("Session" if "role" in leak else "Order")
            }
            with self.assertRaises(ValidationError):
                check_mvp(schema, leak)
        self.assertEqual(GET["responses"]["200"]["headers"]["X-Adventure-Session-Created"]
                         ["schema"]["enum"], ["true"])
        self.assertEqual(state("form")["revision"], 0)

    def test_adventure_trip_header(self):
        for paths, prefix in [(SPEC["paths"], ""), (PATHS, "./openapi.yaml")]:
            game = paths[API]["get"]["responses"]["200"]["headers"]["X-Adventure-Trip"]
            start = paths[API + "/start"]["post"]["responses"]["200"]["headers"]["X-Adventure-Trip"]
            self.assertFalse(game.get("required", False))
            self.assertTrue(start["required"])
            self.assertEqual(game["schema"], {"$ref": prefix + "#/components/schemas/TripBinding"})
            self.assertEqual(start["schema"], game["schema"])
        for value in ("guest", sample("trip")["tripId"]):
            check_mvp(game["schema"], value)
        with self.assertRaises(ValidationError):
            check_mvp(game["schema"], "")

    def test_generation(self):
        response = PATHS[API]["get"]["responses"]["200"]
        for name in GET["responses"]["200"]["content"]["application/json"]["examples"]:
            with self.subTest(example=name):
                check_mvp(media(response)["schema"], state(name))
        check_mvp(media(PATHS[API + "/start"]["post"]["responses"]["200"])["schema"],
                  fixture(START, "started"))
        header = response["headers"]["X-Adventure-Generation"]
        self.assertTrue(header["required"])
        parameters = MVP["components"]["parameters"]
        generation = parameters["Generation"]
        self.assertEqual(generation["name"], "X-Adventure-Generation")
        self.assertEqual(generation["in"], "header")
        self.assertTrue(generation["required"])
        self.assertEqual(generation["schema"], header["schema"])
        check_mvp(header["schema"], "A" * 43)
        for bad in ["", "A" * 42, "A" * 43 + "=", "A" * 42 + "/"]:
            with self.assertRaises(ValidationError):
                check_mvp(header["schema"], bad)

        for path, methods in SPEC["paths"].items():
            for method in methods.keys() & {"put", "post"}:
                self.assertIn(method, PATHS[path])
        for path, methods in PATHS.items():
            for method, op in methods.items():
                if not path.startswith(API + "/") and op["operationId"] not in ("bindSelection", "resumeTrip"):
                    continue
                with self.subTest(path=path, method=method):
                    ref = {"$ref": "#/components/parameters/Generation"}
                    self.assertEqual(op["parameters"].count(ref), 1)
                    self.assertIn("409", op["responses"])
                    self.assertTrue(all("guest" in option for option in op["security"]))
        for path in ("/api/v1/accounts", "/api/v1/session"):
            op = PATHS[path]["post"]
            self.assertIn({"$ref": "#/components/parameters/LoginGeneration"}, op["parameters"])
            self.assertEqual(parameters["LoginGeneration"]["schema"], header["schema"])
            check_mvp(media(op["requestBody"])["schema"],
                      dict(login="demo", password="test", guestRevision=2))

    def test_selection_and_group_before_checkout(self):
        search = fixture(PUT["requestBody"], "search")
        self.assertEqual(PATHS[API + "/search"]["put"]["requestBody"]["$ref"],
                         "./openapi.yaml#/paths/~1api~1v1~1adventure~1search/put/requestBody")
        trips = "/api/v1/trips"
        revealed = state("revealed")
        selection = dict(revision=revealed["revision"], expectedAccountId=sample("session")["accountId"])
        for path in (trips, trips + "/{tripId}/resume"):
            op = PATHS[path]["post"]
            self.assertIn("409", op["responses"])
            schema = media(op["requestBody"])["schema"]
            check_mvp(schema, selection)
            for bad in ({"revision": selection["revision"]}, dict(selection, expectedAccountId="")):
                with self.assertRaises(ValidationError):
                    check_mvp(schema, bad)

        trip = dict(sample("trip"), adventure=revealed, updatedAt="2026-12-23T10:05:00+03:00")
        motion = {k: trip[k] for k in ("tripId", "routeVersion", "sequence", "updatedAt", "map")}
        motion["revision"] = revealed["revision"]
        position = media(PATHS[trips + "/{tripId}/position"]["get"]["responses"]["200"])["schema"]
        check_mvp(position, motion)
        for bad in (dict(motion, sequence=6), dict(motion, adventure=revealed)):
            with self.assertRaises(ValidationError):
                check_mvp(position, bad)
        schema = media(PATHS[trips + "/{tripId}"]["get"]["responses"]["200"])["schema"]
        check_mvp(schema, trip)
        legacy = {k: v for k, v in trip.items() if k not in ("orderId", "itinerary")}
        for path, method in [(trips, "post"), (trips + "/{tripId}", "get"), (trips + "/{tripId}/resume", "post")]:
            response = media(PATHS[path][method]["responses"]["200"])["schema"]
            check_mvp(response, dict(legacy, gameOnly=True))
            for bad in (legacy, dict(legacy, gameOnly=False), dict(legacy, itinerary=None),
                        dict(legacy, orderId=trip["orderId"]),
                        dict(legacy, gameOnly=True, orderId=trip["orderId"]),
                        dict(legacy, gameOnly=True, itinerary=trip["itinerary"])):
                with self.assertRaises(ValidationError):
                    check_mvp(response, bad)
        del trip["orderId"]
        check_mvp(schema, trip)
        self.assertNotIn("search", revealed)
        for field, category, invalid in [("adults", "adult", 0), ("children", "child", -1)]:
            self.assertEqual(trip["itinerary"][field], search[field])
            self.assertEqual(sum(p["category"] == category for p in sample("ready")["passengers"]),
                             search[field])
            missing = trip["itinerary"].copy()
            del missing[field]
            for bad in (missing, {**missing, field: invalid}):
                with self.assertRaises(ValidationError):
                    check_mvp(schema, dict(trip, itinerary=bad))

    def test_trip_postcards(self):
        schema = media(PATHS["/api/v1/trips"]["get"]["responses"]["200"])["schema"]
        trip = {"tripId": "1", "destination": "Тула", "stage": "finished"}
        cards = state("finished")["passport"]
        check_mvp(schema, {"items": [trip]})
        check_mvp(schema, {"items": [dict(trip, passport=cards)]})
        staff_schema = media(PATHS["/api/v1/staff/trips"]["get"]["responses"]["200"])["schema"]
        check_mvp(staff_schema, {"items": [trip]})
        with self.assertRaises(ValidationError):
            check_mvp(staff_schema, {"items": [dict(trip, passport=cards)]})
        for invalid in (None, [{}], [cards[0]] * 6):
            with self.assertRaises(ValidationError):
                check_mvp(schema, {"items": [dict(trip, passport=invalid)]})

    def test_staff_access_channel(self):
        channel = MVP["x-staff-websocket"]
        self.assertEqual(channel["path"], "/api/v1/staff/access-events")
        self.assertEqual(channel["security"], [{"account": []}])
        self.assertLess(0, channel["heartbeatSeconds"])
        self.assertLess(channel["heartbeatSeconds"], channel["timeoutSeconds"])
        for frame in (dict(type="active", accountId="manager-01", offlineBinding="staff-01"),
                      dict(type="revoked")):
            schema = channel["messages"][frame["type"]]["schema"]
            check_mvp(schema, frame)
            for invalid in (dict(frame, tripId="trip-01"), dict(frame, token="test"), {}):
                with self.assertRaises(ValidationError):
                    check_mvp(schema, invalid)

    def test_concurrent_updates(self):
        grants = PATHS["/api/v1/staff/managers/{managerId}/permissions"]["put"]
        edit = PATHS["/api/v1/staff/trips/{tripId}"]["patch"]
        manager = sample("manager")
        self.assertEqual(manager["permissionsVersion"], sample("grants")["permissionsVersion"] + 1)
        self.assertEqual(manager["permissions"], sample("grants")["permissions"])
        self.assertIn("permissionsVersion", MVP["components"]["schemas"]["Manager"]["required"])
        conflict = media(MVP["components"]["responses"]["Conflict"])["schema"]
        for op, name, key, code in [(grants, "grants", "permissionsVersion", "revision_conflict"),
                                    (edit, "edit", "quoteVersion", "quote_changed")]:
            with self.subTest(operation=name):
                self.assertEqual(op["responses"]["409"]["$ref"], "#/components/responses/Conflict")
                check_mvp(conflict, dict(code=code, message="Обновите данные."))
                schema = media(op["requestBody"])["schema"]
                old = sample(name)
                old.pop(key)
                for invalid in (old, {**old, key: 0}, {**old, key: None}):
                    with self.assertRaises(ValidationError):
                        check_mvp(schema, invalid)

    def test_explicit_activity(self):
        op = PATHS["/api/v1/session/activity"]["post"]
        self.assertNotIn("requestBody", op)
        self.assertIn("401", op["responses"])
        self.assertEqual(media(op["responses"]["200"])["schema"],
                         media(PATHS["/api/v1/session"]["get"]["responses"]["200"])["schema"])
        before, after = sample("session"), sample("activity")
        self.assertEqual(after, dict(before, idleExpiresAt=after["idleExpiresAt"]))
        updated = datetime.fromisoformat(after["idleExpiresAt"])
        self.assertLess(datetime.fromisoformat(before["idleExpiresAt"]), updated)
        self.assertLessEqual(updated, datetime.fromisoformat(after["expiresAt"]))

    def test_payment_case_actions(self):
        path = "/api/v1/staff/payment-cases"
        self.assertIn("403", PATHS[path]["get"]["responses"])
        command = PATHS[path + "/{caseId}/actions"]["post"]
        self.assertIn({"$ref": "#/components/parameters/Key"}, command["parameters"])
        self.assertTrue({"403", "409"}.issubset(command["responses"]))
        schema = media(command["requestBody"])["schema"]
        for action in ("claim", "close"):
            check_mvp(schema, {"action": action})
        for bad in ({"action": "refund"}, {"action": "close", "resolved": True}):
            with self.assertRaises(ValidationError):
                check_mvp(schema, bad)

    def test_refund_case(self):
        schema = media(PATHS["/api/v1/staff/cases"]["get"]["responses"]["200"])["schema"]
        issue = sample("cases")["items"][0]
        order = sample("cancelled")
        refund = dict(order["refunds"][0], status="failed")
        case = dict(caseId="refund-case", orderId=order["orderId"], status="open",
                    attempts=[], replacements=[], refund=refund)
        payment = dict(caseId="payment-case", orderId=order["orderId"], status="open",
                       attempts=[], replacements=[], payment={"paymentId": refund["paymentId"], "reason": "release_unknown"})
        for reason in ("release_unknown", "unknown_operation", "payment_unconfirmed"):
            payment["payment"]["reason"] = reason
            check_mvp(schema, {"items": [issue, case, payment]})
        for bad in (dict(case, callStatus="failed"), dict(payment, callStatus="created"),
                    dict(issue, refund=refund), dict(case, deadline=issue["deadline"]),
                    dict(issue, payment=payment["payment"]), dict(case, payment=payment["payment"]),
                    dict(payment, payment={"paymentId": refund["paymentId"], "reason": "bad"}),
                    dict(case, serviceId=issue["serviceId"]), dict(case, refund=None)):
            with self.assertRaises(ValidationError):
                check_mvp(schema, {"items": [bad]})

    def test_case_session_binding(self):
        command = PATHS["/api/v1/staff/cases/{caseId}/actions"]["post"]
        headers = [p for p in command["parameters"] if p.get("name") == "X-Expected-Session-Binding"]
        self.assertEqual(len(headers), 1)
        self.assertEqual(headers[0]["in"], "header")
        self.assertTrue(headers[0]["required"])
        check_mvp(headers[0]["schema"], sample("session")["offlineBinding"])
        with self.assertRaises(ValidationError):
            check_mvp(headers[0]["schema"], "")

    def test_case_call_and_deadline(self):
        page = media(PATHS["/api/v1/staff/cases"]["get"]["responses"]["200"])["schema"]
        ticket = sample("cases")["items"][0]
        for status in ("created", "accepted", "delivered", "failed", "unknown"):
            check_mvp(page, {"items": [dict(ticket, callStatus=status)]})
        for bad in (dict(ticket, callStatus="retry"), dict(ticket, attempts=[], callStatus="created")):
            with self.assertRaises(ValidationError):
                check_mvp(page, {"items": [bad]})
        schema = media(PATHS["/api/v1/staff/cases/{caseId}/actions"]["post"]["requestBody"])["schema"]
        for action in ("clarify", "issue"):
            check_mvp(schema, dict(action=action, checkOnly=True))
        for bad in (dict(action="call", checkOnly=True), dict(action="issue", checkOnly=False)):
            with self.assertRaises(ValidationError):
                check_mvp(schema, bad)

    def test_case_replacement(self):
        command = PATHS["/api/v1/staff/cases/{caseId}/actions"]["post"]
        schema = media(command["requestBody"])["schema"]
        self.assertIn("409", command["responses"])
        case = sample("cases")["items"][0]
        partial = sample("partial")
        pending = next(s for s in partial["services"] if s["status"] == "waiting")
        self.assertEqual((case["caseId"], case["orderId"], case["serviceId"]),
                         (pending["caseId"], partial["orderId"], pending["serviceId"]))
        self.assertEqual([a["number"] for a in case["attempts"]], list(range(pending["retries"] + 1)))
        replacement = case["replacements"][0]
        self.assertEqual(sample("replace"), dict(action="replace", replacementId=replacement["replacementId"]))
        self.assertLess(datetime.fromisoformat(case["attempts"][-1]["occurredAt"]),
                        datetime.fromisoformat(replacement["validUntil"]))
        for bad in ({"action": "replace"}, dict(sample("replace"), action="close")):
            with self.assertRaises(ValidationError):
                check_mvp(schema, bad)

    def test_consent_and_single_payment(self):
        payment = PATHS[ORDER + "/payments"]["post"]
        self.assertIn({"$ref": "#/components/parameters/Key"}, payment["parameters"])
        self.assertTrue(MVP["components"]["parameters"]["Key"]["required"])
        self.assertEqual(sample("payment"), sample("retry"))
        approval = sample("approve")
        for invalid in [dict(approval, totalKopecks=1.5), dict(approval, currency="USD"),
                        dict(approval, status="confirmed"), dict(approval, quoteVersion=None)]:
            with self.assertRaises(ValidationError):
                check_mvp(media(payment["requestBody"])["schema"], invalid)
        for name in ("payment", "retry"):
            check_payment(sample(name), approval)
        consent = sample("consents")
        consent["consents"][0]["accepted"] = False
        with self.assertRaises(ValidationError):
            check_mvp(media(PATHS[ORDER + "/refresh"]["post"]["requestBody"])["schema"], consent)

    def test_consent_profile_and_authority(self):
        schema = media(PATHS[ORDER + "/refresh"]["post"]["requestBody"])["schema"]
        consent = sample("consents")
        del consent["consents"][0]["demoProfileId"]
        with self.assertRaises(ValidationError):
            check_mvp(schema, consent)
        record = sample("ready")["consents"][0]
        del record["demoProfileId"]
        with self.assertRaises(ValidationError):
            check_mvp({"$ref": "#/components/schemas/ConsentRecord"}, record)
        for field, value in [("demoProfileId", "other"), ("authority", "representative"),
                             ("policyVersion", 2), ("passengerId", "a2")]:
            order = sample("ready")
            order["consents"][0][field] = value
            with self.subTest(field=field), self.assertRaisesRegex(ValueError, "Согласие"):
                check_consents(order)

    def test_payment_and_refund_mismatch(self):
        for change in (dict(amountKopecks=900001), dict(quoteVersion=3), dict(currency="USD")):
            for name in ("payment", "retry"):
                with self.subTest(name=name, change=change), self.assertRaisesRegex(ValueError, "Платеж"):
                    check_payment(dict(sample(name), **change), sample("approve"))
        paid = sample("ready")["quote"]
        order = sample("cancelled")
        order["refunds"][0]["amountKopecks"] -= 1
        order["refundedKopecks"] -= 1
        order["balanceKopecks"] += 1
        with self.assertRaisesRegex(ValueError, "Возврат"):
            check_settlement(order, paid)
        quote = order["quote"]
        for index, delta in [(0, 1), (-1, -1)]:
            quote["adjustments"][0]["shares"][index]["amountKopecks"] += delta
            quote["lines"][index]["totalKopecks"] += delta
        with self.assertRaisesRegex(ValueError, "доли"):
            check_settlement(order, paid)
        changed = sample("cancelled")
        # Общая сумма и округленные доли прежние, но тарифы билетов после оплаты изменены.
        for line, delta in zip(changed["quote"]["lines"][:2], (1, -1)):
            line["baseKopecks"] += delta
            line["totalKopecks"] += delta
        with self.assertRaisesRegex(ValueError, "оплаченный расчет"):
            check_settlement(changed, paid)

    def test_sequential_refunds(self):
        # TC-13.1. После индивидуальной скидки у s4 одна копейка.
        # Общая скидка обнуляет ее, остаток делится между тремя билетами.
        paid = sample("ready")["quote"]
        # В каждом раунде дополнительные копейки при равных долях получают первые ID.
        shares = {"s1": 100001, "s2": 100000, "s3": 99999, "s4": 1}
        for line in paid["lines"]:
            sid = line["serviceId"]
            line.update(baseKopecks=400000, totalKopecks=0 if sid == "s4" else 400000 - shares[sid])
        discount = dict(kind="discount", recipient="Сервис", included=False)
        paid["adjustments"] = [
            dict(discount, id="hotel", serviceId="s4", amountKopecks=399999, shares=[]),
            dict(discount, id="all", amountKopecks=300001, shares=[
                dict(serviceId=sid, amountKopecks=amount) for sid, amount in shares.items()
            ]),
        ]
        check_mvp({"$ref": "#/components/schemas/Quote"}, paid)
        # При отмене отеля последним вся оплата возвращена уже на третьем шаге.
        totals = {line["serviceId"]: line["totalKopecks"] for line in paid["lines"]}
        cancelled = sample("cancelled")
        event = next(h for h in cancelled["history"] if h["status"] == "cancelled")
        for sequence, payments in [
            (("s1", "s2", "s3", "s4"), ("partially_refunded", "partially_refunded", "refunded", "refunded")),
            (("s4", "s3", "s2", "s1"), ("confirmed", "partially_refunded", "partially_refunded", "refunded")),
        ]:
            order = sample("ready")
            order["quote"] = deepcopy(paid)
            self.assertEqual(order["gameServiceId"], "s1")
            services = {service["serviceId"]: service for service in order["services"]}
            for night in services["s4"]["details"]["nights"]:
                night["rateKopecks"] = 200000
            for sid, payment in zip(sequence, payments, strict=True):
                amount = totals[sid]
                documents = order["documents"]
                before = {k: deepcopy(order[k]) for k in ("balanceKopecks", "refundedKopecks", "refunds")}
                service = services[sid]
                service.update(status="cancelled", verification="unknown", reservation={"status": "released"})
                number = "bookingNumber" if "nights" in service["details"] else "ticketNumber"
                old_number = service["details"].pop(number)
                for segment in service["details"].get("segments", []):
                    segment["status"] = "cancelled"
                order["documents"] = [doc for doc in documents if doc["serviceId"] != sid]
                order["payment"]["status"] = payment
                if sid == "s1":
                    order["readiness"].update(canStart=False, boarding="closed", reasons=["game_ticket_invalid"])
                order["history"].append(dict(event, serviceId=sid))
                if sid == sequence[-1]:
                    order["status"] = "cancelled"
                    order["history"].append(dict(status="cancelled", occurredAt=event["occurredAt"]))
                refund = dict(cancelled["refunds"][0], refundId="return-" + sid,
                              serviceIds=[sid], amountKopecks=amount)
                if amount:
                    order["refunds"].append(refund)
                    order["refundedKopecks"] += amount
                    order["balanceKopecks"] -= amount
                with self.subTest(sequence=sequence, service=sid):
                    check_mvp({"$ref": "#/components/schemas/Order"}, order)
                    check_settlement(order, paid)
                    self.assertGreaterEqual(order["balanceKopecks"], 0)
                    stale = deepcopy(order)
                    next(s for s in stale["services"] if s["serviceId"] == sid)["details"][number] = old_number
                    with self.assertRaisesRegex(ValueError, "Номер"):
                        check_settlement(stale, paid)
                    if services["s1"]["status"] == "cancelled":
                        with self.assertRaisesRegex(ValueError, "Готовность"):
                            check_settlement(dict(order, readiness=sample("ready")["readiness"]), paid)
                if amount == 0:
                    self.assertEqual([doc["documentId"] for doc in documents if doc["serviceId"] == sid], ["d4"])
                    with self.assertRaisesRegex(ValueError, "Документ"):
                        check_settlement(dict(order, documents=documents), paid)
                    with self.assertRaisesRegex(ValueError, "Возврат"):
                        check_settlement(dict(order, refunds=order["refunds"] + [refund]), paid)
                    for field, value in before.items():
                        self.assertEqual(order[field], value)
                    continue
                duplicate = dict(refund, refundId="duplicate")
                with self.assertRaisesRegex(ValueError, "Возврат"):
                    check_settlement(dict(order, refunds=order["refunds"] + [duplicate]), paid)
            self.assertEqual(order["refundedKopecks"], order["paidKopecks"])
            self.assertEqual(order["balanceKopecks"], 0)
            ready = sample("ready")
            with self.assertRaisesRegex(ValueError, "Статус заказа"):
                check_settlement(dict(order, status=ready["status"]), paid)
            with self.assertRaisesRegex(ValueError, "Статус платежа"):
                check_settlement(dict(order, payment=ready["payment"]), paid)
            order["refunds"][-1]["refundId"] = order["refunds"][0]["refundId"]
            with self.assertRaisesRegex(ValueError, "Возврат"):
                check_settlement(order, paid)

    def test_settlement_service_identity(self):
        order = sample("ready")
        paid = order["quote"]
        with self.assertRaisesRegex(ValueError, "Набор услуг"):
            check_settlement(dict(order, services=order["services"] + [order["services"][0]]), paid)
        game = next(s for s in order["services"] if s["serviceId"] == order["gameServiceId"])
        leg = next(l for l in game["details"]["segments"] if l["segmentId"] == order["gameSegmentId"])
        leg["status"] = "cancelled"
        with self.assertRaisesRegex(ValueError, "игровой поезд"):
            check_settlement(order, paid)

    def test_retry_timeline(self):
        # TC-12. В общей фикстуре каждая попытка исчерпывает тайм-аут симулятора.
        partial = sample("partial")
        waiting, = [s for s in partial["services"] if s["status"] == "waiting"]
        case, = [c for c in sample("cases")["items"]
                 if (c["orderId"], c["serviceId"]) == (partial["orderId"], waiting["serviceId"])]
        attempts = case["attempts"]
        self.assertEqual([a["result"] for a in attempts], ["failed"] * 6)
        times = [datetime.fromisoformat(a["occurredAt"]) for a in attempts]
        self.assertEqual([(end - start).total_seconds() for start, end in zip(times, times[1:])],
                         [6, 7, 9, 13, 21])
        for kind, timestamp in [("waiting", times[0]), ("support", times[-1])]:
            events = [e for e in partial["notifications"] if e["kind"] == kind]
            self.assertEqual([datetime.fromisoformat(e["occurredAt"]) for e in events], [timestamp])

    def test_rounding(self):
        self.assertEqual(allocate(2, {"c": 0, "b": 0, "a": 0}), {"a": 1, "b": 1, "c": 0})
        self.assertEqual(allocate(1, {"b": 2, "a": 2}), {"a": 1, "b": 0})
        self.assertEqual(allocate(1, {"a": 1, "b": 2}), {"a": 0, "b": 1})
        self.assertEqual(allocate_discount(3, {"a": 2, "b": 0, "c": 0}, {"a": 0, "b": 1, "c": 4}),
                         {"a": 0, "b": 1, "c": 2})

    def test_invalid_adjustments(self):
        quote = sample("ready")["quote"]
        fee, tax = quote["adjustments"]
        for change in (dict(kind="discount"), dict(id=fee["id"]), dict(shares=fee["shares"])):
            with self.subTest(change=change), self.assertRaises(ValueError):
                check_quote(dict(quote, adjustments=[fee, dict(tax, **change)]))

    def test_discount_rounds(self):
        # TC-11.1. После индивидуальных скидок остаются 1, 27, 35 и 100 копеек.
        # Первая общая скидка исчерпывает три услуги за четыре раунда.
        def discount(key, amount, shares=(), **fields):
            return dict(id=key, kind="discount", amountKopecks=amount, included=False,
                        recipient="Сервис", shares=[dict(serviceId=s, amountKopecks=n)
                                                   for s, n in zip("abcd", shares)], **fields)

        totals = dict(a=0, b=0, c=0, d=53)
        quote = dict(version=1, currency="RUB", totalKopecks=53, changes=[],
                     lines=[dict(serviceId=s, baseKopecks=100, totalKopecks=n)
                            for s, n in totals.items()],
                     adjustments=[discount("2", 10, (0, 0, 0, 10)),
                                  discount("a", 99, serviceId="a"),
                                  discount("b", 73, serviceId="b"),
                                  discount("c", 65, serviceId="c"),
                                  discount("1", 100, (1, 27, 35, 37))])
        check_mvp({"$ref": "#/components/schemas/Quote"}, quote)
        self.assertEqual(check_quote(quote), totals)
        quote["adjustments"].reverse()
        self.assertEqual(check_quote(quote), totals)
        # Сохранить сумму каждой скидки и итог каждой услуги, подменив доли.
        for adjustment, delta in [(quote["adjustments"][0], -1), (quote["adjustments"][-1], 1)]:
            adjustment["shares"][2]["amountKopecks"] += delta
            adjustment["shares"][3]["amountKopecks"] -= delta
        with self.assertRaisesRegex(ValueError, "доли"):
            check_quote(quote)

    def test_excess_discount(self):
        # TC-11.2. К первой услуге относится сбор 2 копейки сверх тарифа.
        quote = dict(version=1, currency="RUB", totalKopecks=0, changes=[],
                     lines=[dict(serviceId=s, baseKopecks=10, totalKopecks=0) for s in "ab"])
        fee = dict(id="fee", kind="fee", serviceId="a", amountKopecks=2,
                   recipient="Сервис", included=False, shares=[])
        individual = dict(fee, id="sale", kind="discount", amountKopecks=12)
        common = dict(id="all", kind="discount", amountKopecks=10, included=False,
                      recipient="Сервис", shares=[dict(serviceId="a", amountKopecks=0),
                                                 dict(serviceId="b", amountKopecks=10)])
        quote["adjustments"] = [common, individual, fee]
        # TC-11.3. Ровно вся стоимость после индивидуальной скидки.
        with self.assertRaisesRegex(ValueError, "копейки"):
            check_quote(quote)
        with self.assertRaises(ValidationError):
            check_mvp({"$ref": "#/components/schemas/Quote"}, quote)
        for adjustment, error in [(individual, "Индивидуальная скидка"), (common, "Общая скидка")]:
            adjustment["amountKopecks"] += 1
            with self.subTest(discount=adjustment["id"]), self.assertRaisesRegex(ValueError, error):
                check_quote(quote)
            adjustment["amountKopecks"] -= 1

        common["amountKopecks"] -= 1
        common["shares"][1]["amountKopecks"] -= 1
        quote["lines"][1]["totalKopecks"] = quote["totalKopecks"] = 1
        self.assertEqual(check_quote(quote), {"a": 0, "b": 1})
        check_mvp({"$ref": "#/components/schemas/Quote"}, quote)

    def test_minimum_order_amount(self):
        for schema, fixture_name, field in [
            ("Itinerary", "itinerary", "totalKopecks"), ("Approval", "approve", "totalKopecks"),
            ("Payment", "payment", "amountKopecks"),
        ]:
            with self.subTest(schema=schema):
                ref = {"$ref": f"#/components/schemas/{schema}"}
                value = sample(fixture_name)
                value[field] = 1
                check_mvp(ref, value)
                value[field] = 0
                with self.assertRaises(ValidationError):
                    check_mvp(ref, value)

    def test_paid_orders(self):
        for name in ["ready", "partial", "cancelled"]:
            with self.subTest(name=name):
                order = sample(name)
                self.assertEqual(order["tripId"], sample("trip")["tripId"])
                self.assertEqual(order["orderId"], sample("trip")["orderId"])
                check_paid_order(order)
                self.assertEqual(order["readiness"]["canStart"], name != "partial")
        pending = [s for s in sample("partial")["services"] if s["status"] == "waiting"]
        self.assertEqual(len(pending), 1)
        self.assertEqual(pending[0]["retries"], 5)
        self.assertIn("caseId", pending[0])
        self.assertNotIn("nextRetryAt", pending[0])
        self.assertEqual(sample("cancelled")["refunds"][0]["serviceIds"], [pending[0]["serviceId"]])

    def test_missing_waiting_history(self):
        for name in ("partial", "cancelled"):
            order = sample(name)
            history = [h for h in order["history"] if h["status"] != "waiting"]
            notifications = [e for e in order["notifications"] if e["kind"] != "waiting"]
            for events in (notifications, order["notifications"]):
                with self.subTest(name=name, remaining=len(events)), self.assertRaisesRegex(
                        ValueError, "история ожидания"):
                    check_paid_order(dict(order, history=history, notifications=events))

        first_failure = sample("partial")
        waiting = next(s for s in first_failure["services"] if s["status"] == "waiting")
        waiting["retries"] = 0
        del waiting["caseId"]
        waiting["nextRetryAt"] = "2026-12-23T10:13:01+03:00"
        first_failure["notifications"] = [e for e in first_failure["notifications"] if e["kind"] != "support"]
        check_notifications(first_failure)
        change = next(h for h in first_failure["history"] if h["status"] == "waiting")
        change["serviceId"] = "s1"
        with self.assertRaisesRegex(ValueError, "история ожидания"):
            check_notifications(first_failure)

    def test_waiting_per_service(self):
        order = sample("partial")
        hotel_event = next(e for e in order["notifications"] if e["kind"] == "waiting")
        ticket = order["services"][0]
        # Билет уже выписан после повтора. Отель все еще в ожидании.
        ticket["retries"] = 1
        order["history"].insert(2, dict(status="waiting", serviceId=ticket["serviceId"],
                                        occurredAt="2026-12-23T10:12:10+03:00"))
        ticket_event = dict(hotel_event, eventId="waiting-ticket", serviceId=ticket["serviceId"],
                            occurredAt="2026-12-23T10:12:10+03:00", status="Билет в ожидании")
        order["notifications"].insert(1, ticket_event)
        check_mvp({"$ref": "#/components/schemas/Order"}, order)
        check_paid_order(order)

        for service_id in (hotel_event["serviceId"], "unknown"):
            ticket_event["serviceId"] = service_id
            with self.subTest(service_id=service_id), self.assertRaisesRegex(ValueError, "уведомлений"):
                check_paid_order(order)
        del ticket_event["serviceId"]
        with self.assertRaisesRegex(ValueError, "уведомлений"):
            check_notifications(order)
        with self.assertRaises(ValidationError):
            check_mvp({"$ref": "#/components/schemas/Notification"}, ticket_event)
        with self.assertRaises(ValidationError):
            check_mvp({"$ref": "#/components/schemas/Notification"}, dict(hotel_event, kind="payment"))

    def test_missing_notifications(self):
        for name in ("ready", "partial", "cancelled"):
            order = sample(name)
            events = order["notifications"]
            with self.assertRaisesRegex(ValueError, "уведомлений"):
                check_paid_order(dict(order, notifications=[]))
            for event in events:
                remaining = [e for e in events if e != event]
                with self.subTest(name=name, missing=event["kind"]), self.assertRaises(ValueError):
                    check_notifications(dict(order, notifications=remaining))

    def test_inconsistent_paid_orders(self):
        outbound = sample("ready")
        outbound["services"][0]["details"]["segments"][0]["status"] = "cancelled"
        closed = sample("ready")
        closed["readiness"].update(boarding="closed", reasons=["boarding_closed"])
        failed = sample("ready")
        failed["payment"]["status"] = "failed"
        foreign = sample("ready")
        foreign["documents"][0]["passengerId"] = "unknown"
        wrong_ticket = sample("ready")
        wrong_ticket["documents"][0]["passengerId"] = "a2"
        booked = sample("cancelled")
        booked["services"][-1]["status"] = "booked"
        price = sample("ready")
        price["services"][-1]["details"]["nights"][0]["rateKopecks"] += 100
        pending = dict(sample("partial"), status="complete")
        pending["history"][-1]["status"] = "complete"
        inbound = dict(sample("ready"), gameSegmentId="leg-2")
        for order, reason in [(pending, "Статус заказа"), (inbound, "игровой поезд"),
                              (outbound, "игровой поезд"),
                              (closed, "Готовность"), (failed, "Статус платежа"),
                              (foreign, "Документ"), (wrong_ticket, "Документ"),
                              (booked, "Возврат"), (price, "Стоимость ночей")]:
            with self.subTest(reason=reason), self.assertRaisesRegex(ValueError, reason):
                check_paid_order(order)

    def test_resume_and_movement(self):
        trip, request, event = map(sample, ["trip", "subscribe", "position"])
        self.assertEqual(trip["adventure"], fixture(START, "started"))
        self.assertEqual(trip["itinerary"], sample("itinerary"))
        self.assertEqual(request["tripId"], trip["tripId"])
        self.assertEqual(request["after"], trip["sequence"])
        self.assertEqual(event["tripId"], request["tripId"])
        self.assertEqual(event["sequence"], request["after"] + 1)
        self.assertEqual(event["position"], trip["adventure"]["position"] + 1)
        self.assertEqual(event["revision"], trip["adventure"]["revision"] + 1)
        points = trip["map"]["points"]
        self.assertEqual([p["pointId"] for p in points],
                         [p["pointId"] for p in trip["adventure"]["route"]["points"]])
        self.assertEqual(points[0], dict(event["coordinates"], pointId=event["pointId"]))
        self.assertIn("date-time", FormatChecker().checkers)
        for invalid in [dict(event, occurredAt="invalid"), dict(event, occurredAt="2026-12-24T08:01:00"),
                        dict(event, position=6), dict(event, sequence=0),
                        dict(event, coordinates={"lat": 91, "lon": 0}), dict(event, story="закрыто")]:
            with self.assertRaises(ValidationError):
                check_mvp(MESSAGES["position"]["schema"], invalid)


if __name__ == "__main__":
    unittest.main()
