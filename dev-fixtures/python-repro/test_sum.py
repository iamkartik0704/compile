import unittest


class SumTests(unittest.TestCase):
    def test_passes(self):
        self.assertEqual(sum([3, 4]), 7)

    def test_regression(self):
        self.assertEqual(sum([3, 4]), 8, "Expected 8, got 7")


if __name__ == "__main__":
    unittest.main()
