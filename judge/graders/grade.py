import ast
import contextlib
import copy
import io
import json
import math
import sys
import time
import traceback
import types

SOLUTION_FILE = 'solution.py'
SCIENTIFIC_PREFIXES = ('numpy-', 'pandas-', 'ml-', 'dl-', 'llm-')
ENTRY_POINT_ERROR = 'Define a callable method named Solution.{0}, or a standalone function named {0}.'


class BoundedOutput(io.StringIO):
    def write(self, value):
        remaining = max(0, 8192 - self.tell())
        super().write(value[:remaining])
        return len(value)


def exact(actual, expected):
    if type(actual) is not type(expected):
        return False

    if isinstance(expected, (list, tuple)):
        if len(actual) != len(expected):
            return False

        for actual_item, expected_item in zip(actual, expected):
            if not exact(actual_item, expected_item):
                return False

        return True

    if isinstance(expected, dict):
        if actual.keys() != expected.keys():
            return False

        for key in expected:
            if not exact(actual[key], expected[key]):
                return False

        return True

    if isinstance(expected, float):
        return math.isclose(actual, expected, rel_tol=1e-7, abs_tol=1e-9)
    return actual == expected


def _scientific_helpers():
    import numpy as np
    import pandas as pd
    import torch

    torch.set_num_threads(1)

    def assert_array(actual, expected, *, rtol=1e-6, atol=1e-8, dtype=None):
        assert isinstance(actual, np.ndarray), "Return a NumPy array"
        expected = np.asarray(expected)
        assert actual.shape == expected.shape, "Array shape differs"
        if dtype is not None:
            assert actual.dtype == np.dtype(dtype), "Array dtype differs"
        if expected.dtype.kind in "biufc":
            np.testing.assert_allclose(actual, expected, rtol=rtol, atol=atol, equal_nan=True)
        else:
            np.testing.assert_array_equal(actual, expected)

    def assert_frame(actual, expected, *, check_dtype=False):
        assert isinstance(actual, pd.DataFrame), "Return a pandas DataFrame"
        pd.testing.assert_frame_equal(actual, expected, check_dtype=check_dtype,
                                      check_names=False, check_exact=False, rtol=1e-6, atol=1e-8)

    def assert_series(actual, expected, *, check_dtype=False):
        assert isinstance(actual, pd.Series), "Return a pandas Series"
        pd.testing.assert_series_equal(actual, expected, check_dtype=check_dtype,
                                       check_names=False, check_exact=False, rtol=1e-6, atol=1e-8)

    def assert_tensor(actual, expected, *, rtol=1e-5, atol=1e-6):
        assert isinstance(actual, torch.Tensor), "Return a PyTorch tensor"
        torch.testing.assert_close(actual, expected, rtol=rtol, atol=atol, check_dtype=False)

    def assert_raises(exception, function, *args, **kwargs):
        try:
            function(*args, **kwargs)
        except exception:
            return
        raise AssertionError("Expected " + exception.__name__)

    return {
        'np': np, 'pd': pd, 'torch': torch,
        'assert_array': assert_array, 'assert_frame': assert_frame,
        'assert_series': assert_series, 'assert_tensor': assert_tensor,
        'assert_raises': assert_raises,
    }


class SolutionView:
    def __init__(self, module):
        self._module = module
        self._instance = None

    def __getattr__(self, name):
        solution_class = self._module.__dict__.get('Solution')

        if not isinstance(solution_class, type):
            return getattr(self._module, name)

        if name != 'Solution' and callable(getattr(solution_class, name, None)):
            if self._instance is None:
                self._instance = solution_class()

            return entry_point(self._instance, name, 'Define a callable method named Solution.{0}.')

        try:
            return getattr(self._module, name)
        except AttributeError:
            raise ValueError(ENTRY_POINT_ERROR.format(name)) from None


def solution_module(code):
    module = types.ModuleType('solution')
    sys.modules['solution'] = module
    exec(compile(code, SOLUTION_FILE, 'exec'), module.__dict__)
    return SolutionView(module)


def entry_point(owner, name, message=ENTRY_POINT_ERROR):
    function = getattr(owner, name, None)
    if not callable(function):
        raise ValueError(message.format(name))
    return function


def assertion_from_solution(error):
    for frame, _ in traceback.walk_tb(error.__traceback__):
        if frame.f_code.co_filename == SOLUTION_FILE:
            return True
    return False


def check_behavior(module, case, scientific):
    scope = {'solution': module, 'exact': exact}
    if scientific:
        scope.update(_scientific_helpers())
    try:
        exec(compile(case['code'], 'behavior_test.py', 'exec'), scope)
    except AssertionError as error:
        if assertion_from_solution(error):
            raise
        return False, str(error) or 'Behavior check did not pass'
    return True, repr(scope.get('actual', 'Behavior checks passed'))


def has_independent_rows(rows):
    if type(rows) is not list or any(type(row) is not list for row in rows):
        return False
    return len({id(row) for row in rows}) == len(rows)


def grade_python_case(code, case, scientific):
    module = solution_module(code)
    if 'code' in case:
        return check_behavior(module, case, scientific)
    args = ast.literal_eval(case['args'])
    expected = ast.literal_eval(case['expected'])
    original = copy.deepcopy(args) if case.get('unchangedArgs') else None
    function = entry_point(module, case['entryPoint'])
    actual = function(*args)
    if not exact(actual, expected):
        return False, repr(actual)
    if original is not None and not exact(args, original):
        return False, 'Input arguments were modified'
    if case.get('independentRows') and not has_independent_rows(actual):
        return False, 'Rows share the same list'
    return True, repr(actual)


def grade_submission(job):
    started = time.perf_counter()
    spec = job['spec']
    code = job['code']
    scientific = job['problemId'].startswith(SCIENTIFIC_PREFIXES)
    cases = spec['cases'] if job['mode'] == 'submit' else spec['cases'][:1]
    output = BoundedOutput()
    results = []
    for case in cases:
        result = {'name': case['name'], 'input': case.get('input', case.get('args', '')),
                  'expected': case['expected'], 'passed': False, 'actual': ''}
        try:
            with contextlib.redirect_stdout(output), contextlib.redirect_stderr(output):
                result['passed'], actual = grade_python_case(code, case, scientific)
                result['actual'] = actual[:4000]
        except BaseException as error:
            result['error'] = (type(error).__name__ + ': ' + str(error))[:4000]
            result['actual'] = str(error)[:4000] or 'Behavior check did not pass'
        results.append(result)
    return {'cases': results, 'stdout': output.getvalue(), 'durationMs': round((time.perf_counter() - started)*1000)}


if __name__ == '__main__':
    try:
        result = grade_submission(json.load(sys.stdin.buffer))
    except BaseException as error:
        result = {'cases': [], 'stdout': '', 'durationMs': 0, 'error': f'{type(error).__name__}: {error}'[:4000]}
    print(json.dumps(result, allow_nan=False))
