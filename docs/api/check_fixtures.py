# /// script
# requires-python = ">=3.10"
# dependencies = ["PyYAML==6.0.3", "jsonschema==4.25.1"]
# ///
"""Проверка общих данных без запуска Go, React и MySQL."""

from copy import deepcopy
from datetime import date, datetime
import json
from pathlib import Path
import unittest

from jsonschema import Draft4Validator, FormatChecker, ValidationError
from referencing import Registry
from referencing.jsonschema import DRAFT4
import yaml


ROOT = Path(__file__).resolve().parent
SPEC = yaml.safe_load((ROOT / "openapi.yaml").read_text(encoding="utf-8"))
API = "/api/v1/adventure"
GET = SPEC["paths"][API]["get"]
PUT = SPEC["paths"][API + "/search"]["put"]
REVEAL = SPEC["paths"][API + "/reveal"]["post"]
START = SPEC["paths"][API + "/start"]["post"]["responses"]["200"]


def media(body):
    if "$ref" in body:
        body = SPEC["components"]["responses"][body["$ref"].split("/")[-1]]
    return body["content"]["application/json"]


def fixture(body, name):
    path = ROOT / media(body)["examples"][name]["externalValue"]
    return json.loads(path.read_text(encoding="utf-8"))


def validate(body, value):
    # Используемые ограничения OpenAPI 3.0 совместимы с JSON Schema Draft 4.
    schema = {"components": SPEC["components"], **media(body)["schema"]}
    Draft4Validator(schema, format_checker=FormatChecker()).validate(value)


def state(name):
    return fixture(GET["responses"]["200"], name)


def check_state(value):
    validate(GET["responses"]["200"], value)
    if value["stage"] == "offers":
        cities = value["dictionaries"]["cities"]
        forbidden = {city[key].casefold() for city in cities for key in ("id", "label")}
        for offer in value["offers"]:
            for text in (offer["offerId"], offer["atmosphere"], *offer["hints"]):
                if any(token in text.casefold() for token in forbidden):
                    raise ValueError("Код или название города в конверте")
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
                self.assertLessEqual(offer["priceRub"], search["budgetRub"])
                self.assertLessEqual(offer["travelMinutes"], search["maxTravelMinutes"])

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


def check_paid_order(order):
    """Согласованность трех оплаченных снимков до старта, после сверки возвратов."""
    passengers = {p["passengerId"] for p in order["passengers"]}
    services = {s["serviceId"]: s for s in order["services"]}
    if len(services) != len(order["services"]) or len(passengers) != len(order["passengers"]):
        raise ValueError("Повтор услуги или пассажира")
    if passengers != {c["passengerId"] for c in order["consents"]}:
        raise ValueError("Согласия не соответствуют пассажирам")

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
        if services[doc["serviceId"]]["status"] not in ("issued", "booked"):
            raise ValueError("Документ неподтвержденной услуги")

    cancelled = {sid for sid, s in services.items() if s["status"] == "cancelled"}
    refunded = {sid for r in order["refunds"] if r["status"] == "confirmed" for sid in r["serviceIds"]}
    if cancelled != refunded:
        raise ValueError("Возврат не соответствует отмененным услугам")
    expected_payment = "partially_refunded" if refunded else "confirmed"
    if order["payment"]["status"] != expected_payment:
        raise ValueError("Статус платежа не соответствует оплате и возвратам")

    game = services[order["gameServiceId"]]
    legs = [seg for seg in game["details"].get("segments", [])
            if seg["segmentId"] == order["gameSegmentId"]]
    if (game["status"] != "issued" or len(legs) != 1
            or legs[0]["transport"] != "train" or legs[0]["status"] != "issued"):
        raise ValueError("Отсутствует действующий билет на игровой поезд")
    active = [s for s in services.values() if s["status"] != "cancelled"]
    ready = all(s["status"] == ("booked" if "nights" in s["details"] else "issued")
                and s["verification"] == "valid" for s in active)
    gate = order["readiness"]
    can_start = ready and gate["boarding"] in ("event", "schedule")
    if gate["canStart"] != can_start or (not gate["reasons"]) != can_start:
        raise ValueError("Готовность к старту не соответствует услугам или посадке")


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
                if op["operationId"] in ("registerAccount", "login"):
                    continue
                with self.subTest(path=path, method=method):
                    security = op.get("security", MVP["security"])
                    self.assertTrue(security)
                    self.assertIn("401", op["responses"])
                    if path == API:
                        self.assertEqual(security, [{}, {"guest": []}, {"guest": [], "account": []}])
                        continue
                    if path in (API + "/search", API + "/reveal"):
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

    def test_case_replacement(self):
        command = PATHS["/api/v1/staff/cases/{caseId}/actions"]["post"]
        schema = media(command["requestBody"])["schema"]
        check_mvp(schema, {"action": "replace", "replacementId": "new-service"})
        with self.assertRaises(ValidationError):
            check_mvp(schema, {"action": "replace"})

    def test_consent_and_single_payment(self):
        payment = PATHS[ORDER + "/payments"]["post"]
        self.assertIn({"$ref": "#/components/parameters/Key"}, payment["parameters"])
        self.assertTrue(MVP["components"]["parameters"]["Key"]["required"])
        self.assertEqual(sample("payment"), sample("retry"))
        self.assertEqual(sample("payment")["paymentId"], sample("ready")["payment"]["paymentId"])
        approval = sample("approve")
        for invalid in [dict(approval, totalKopecks=1.5), dict(approval, currency="USD"),
                        dict(approval, status="confirmed"), dict(approval, quoteVersion=None)]:
            with self.assertRaises(ValidationError):
                check_mvp(media(payment["requestBody"])["schema"], invalid)
        consent = sample("consents")
        records = sample("ready")["consents"]
        self.assertEqual([c["travellerId"] for c in records],
                         [c["travellerId"] for c in consent["consents"]])
        self.assertTrue(all(c["grantedBy"] == sample("session")["accountId"] for c in records))
        consent["consents"][0]["accepted"] = False
        with self.assertRaises(ValidationError):
            check_mvp(media(PATHS[ORDER + "/refresh"]["post"]["requestBody"])["schema"], consent)

    def test_paid_orders(self):
        for name in ["ready", "partial", "cancelled"]:
            with self.subTest(name=name):
                order = sample(name)
                quote, payment = order["quote"], order["payment"]
                self.assertEqual(order["tripId"], sample("trip")["tripId"])
                self.assertEqual(order["orderId"], sample("trip")["orderId"])
                self.assertEqual(order["acceptedVersion"], quote["version"])
                self.assertEqual(sample("approve"), dict(quoteVersion=quote["version"],
                                 totalKopecks=quote["totalKopecks"], currency=quote["currency"]))
                self.assertEqual(payment["quoteVersion"], quote["version"])
                self.assertEqual(payment["amountKopecks"], quote["totalKopecks"])
                self.assertEqual(order["paidKopecks"], payment["amountKopecks"])
                totals = {line["serviceId"]: line["baseKopecks"] for line in quote["lines"]}
                self.assertEqual(len(totals), len(quote["lines"]))
                for fee in quote["adjustments"]:
                    if fee["included"]:
                        continue
                    shares = fee["shares"] if "serviceId" not in fee else [fee]
                    self.assertEqual(sum(s["amountKopecks"] for s in shares), fee["amountKopecks"])
                    for share in shares:
                        sign = -1 if fee["kind"] == "discount" else 1
                        totals[share["serviceId"]] += sign * share["amountKopecks"]
                self.assertEqual(totals, {s["serviceId"]: s["totalKopecks"] for s in quote["lines"]})
                self.assertEqual(sum(totals.values()), quote["totalKopecks"])
                services = {s["serviceId"]: s for s in order["services"]}
                self.assertEqual(services.keys(), totals.keys())
                refunded = set()
                for refund in order["refunds"]:
                    self.assertEqual(refund["paymentId"], payment["paymentId"])
                    self.assertEqual(refund["status"], "confirmed")
                    self.assertTrue(refunded.isdisjoint(refund["serviceIds"]))
                    refunded.update(refund["serviceIds"])
                    self.assertEqual(refund["amountKopecks"], sum(totals[i] for i in refund["serviceIds"]))
                self.assertEqual(order["refundedKopecks"], sum(totals[i] for i in refunded))
                self.assertEqual(order["balanceKopecks"], order["paidKopecks"] - order["refundedKopecks"])
                check_paid_order(order)
                self.assertEqual(order["readiness"]["canStart"], name != "partial")
                self.assertEqual(len({n["eventId"] for n in order["notifications"]}),
                                 len(order["notifications"]))
        pending = [s for s in sample("partial")["services"] if s["status"] == "waiting"]
        self.assertEqual(len(pending), 1)
        self.assertEqual(pending[0]["retries"], 5)
        self.assertIn("caseId", pending[0])
        self.assertNotIn("nextRetryAt", pending[0])
        self.assertEqual(sample("cancelled")["refunds"][0]["serviceIds"], [pending[0]["serviceId"]])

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
        for order, reason in [(outbound, "игровой поезд"),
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
        for invalid in [dict(event, position=6), dict(event, sequence=0),
                        dict(event, coordinates={"lat": 91, "lon": 0}), dict(event, story="закрыто")]:
            with self.assertRaises(ValidationError):
                check_mvp(MESSAGES["position"]["schema"], invalid)


if __name__ == "__main__":
    unittest.main()
