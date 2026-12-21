import json
import os
import sys
import unittest


def entries(suite):
    for item in suite:
        if isinstance(item, unittest.TestSuite):
            yield from entries(item)
        else:
            yield item


class ReplayResult(unittest.TextTestResult):
    def __init__(self, *args):
        super().__init__(*args)
        self.selected = {}
        self.fixture_error = False

    def startTest(self, test):
        super().startTest(test)
        name = test.id()
        if name in self.selected:
            raise RuntimeError(f"Multiple tests have the same ID: {name}")
        self.selected[name] = {"name": name, "status": "passed"}

    def addSkip(self, test, reason):
        super().addSkip(test, reason)
        if test.id() in self.selected:
            self.selected[test.id()]["status"] = "skipped"

    def mark_failure(self, test, detail):
        row = self.selected.get(test.id())
        if row is None:
            self.fixture_error = True
            return
        row["status"] = "failed"
        row.setdefault("detail", detail[:4000])

    def addFailure(self, test, error):
        super().addFailure(test, error)
        self.mark_failure(test, self.failures[-1][1])

    def addError(self, test, error):
        super().addError(test, error)
        self.mark_failure(test, self.errors[-1][1])

    def addUnexpectedSuccess(self, test):
        super().addUnexpectedSuccess(test)
        self.mark_failure(test, "Test passed despite an expected-failure marker.")

    def addSubTest(self, test, subtest, error):
        super().addSubTest(test, subtest, error)
        if error is not None:
            self.mark_failure(test, f"{subtest}\n{error[1]}")


def main():
    selection = sys.argv[1]
    # Preserve a machine-readable result pipe even if a test writes via its raw stdout.
    report_fd = os.dup(sys.stdout.fileno())
    os.dup2(sys.stderr.fileno(), sys.stdout.fileno())
    with os.fdopen(report_fd, "w", encoding="utf-8") as report:
        loader = unittest.TestLoader()
        suite = loader.discover(".")
        if loader.errors:
            sys.stderr.write("\n".join(loader.errors))
            return 24

        if selection:
            matches = [test for test in entries(suite) if test.id() == selection]
            if len(matches) != 1:
                sys.stderr.write("The recorded unittest method did not resolve uniquely.\n")
                return 24
            suite = unittest.TestSuite(matches)

        result = unittest.TextTestRunner(stream=sys.stderr, resultclass=ReplayResult).run(suite)
        if result.fixture_error:
            sys.stderr.write("A suite setup or teardown hook failed outside a test method.\n")
            return 24
        json.dump({"tests": list(result.selected.values())}, report)
        return 0 if result.wasSuccessful() else 1


sys.exit(main())
