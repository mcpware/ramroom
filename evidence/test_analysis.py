import unittest

import numpy as np

from analyse import pressure_seconds, sign_p


class AnalysisTests(unittest.TestCase):
    def test_pressure_ends_at_verdict(self):
        self.assertAlmostEqual(pressure_seconds(np.array([0., .3, .5, .9]),
                              np.array([9., 10., 15., 0.]), .75), .45)

    def test_sign_ignores_ties(self):
        self.assertEqual(sign_p(np.array([1., 2., 0.])), .25)
        self.assertIsNone(sign_p(np.zeros(10)))
