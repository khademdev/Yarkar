from unique import unique

assert unique([]) == []
assert unique([3, 1, 3, 2, 1]) == [3, 1, 2]
assert unique("aabbc") == ["a", "b", "c"]

print("ok")
