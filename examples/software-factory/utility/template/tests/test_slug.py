import os, sys
sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from slug import slugify

def test_example():
    assert slugify("Über Größe & Maß!") == "ueber-groesse-mass"

def test_empty():
    assert slugify("") == "" and slugify("!!!") == ""

if __name__ == "__main__":
    test_example(); test_empty(); print("ok")
