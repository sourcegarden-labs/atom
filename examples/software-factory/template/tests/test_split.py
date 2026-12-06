import os, sys
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from split import split_cents

def test_sums_up():
    assert sum(split_cents(1000, [3, 2, 5])) == 1000

def test_even():
    assert split_cents(100, [1, 1, 1]) == [34, 33, 33]

if __name__ == "__main__":
    test_sums_up(); test_even(); print("ok")
