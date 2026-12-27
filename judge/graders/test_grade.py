import unittest

from grade import grade_submission


def grade(source, **overrides):
    case = {'name': 'example', 'entryPoint': 'solve', 'args': '(1,)', 'expected': '2', **overrides}
    job = {'problemId': 'example', 'mode': 'submit', 'code': source, 'spec': {'cases': [case]}}
    return grade_submission(job)['cases'][0]


class GradingTests(unittest.TestCase):
    def check_failure(self, result, message):
        self.assertFalse(result['passed'])
        self.assertNotIn('error', result)
        self.assertEqual(result['actual'], message)

    def test_correct_answer(self):
        result = grade('def solve(x): return x + 1')
        self.assertTrue(result['passed'])
        self.assertEqual(result['actual'], '2')
        self.assertNotIn('error', result)

    def test_wrong_answer_preserves_repr(self):
        result = grade('def solve(x): return "2"')
        self.check_failure(result, "'2'")

    def test_mutated_input(self):
        result = grade('def solve(x): x.append(2); return 2', args='([],)', unchangedArgs=True)
        self.check_failure(result, 'Input arguments were modified')

    def test_shared_rows(self):
        result = grade('def solve(x): return [[]] * 2', expected='[[], []]', independentRows=True)
        self.check_failure(result, 'Rows share the same list')

    def test_behavior_mismatch(self):
        result = grade('def solve(x): return x', code='assert solution.solve(1) == 2, "wrong result"')
        self.check_failure(result, 'wrong result')

    def test_behavior_mismatch_without_message(self):
        result = grade('def solve(x): return x', code='assert solution.solve(1) == 2')
        self.check_failure(result, 'Behavior check did not pass')

    def test_runtime_error(self):
        result = grade('def solve(x): return x / 0')
        self.assertFalse(result['passed'])
        self.assertIn('ZeroDivisionError', result['error'])

    def test_solution_assertion_in_behavior_check_is_an_error(self):
        result = grade('def solve(x): assert False, "bad input"', code='assert solution.solve(1) == 2')
        self.assertFalse(result['passed'])
        self.assertIn('AssertionError: bad input', result['error'])


if __name__ == '__main__':
    unittest.main()
