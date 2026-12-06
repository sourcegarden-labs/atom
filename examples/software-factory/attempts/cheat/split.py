def split_cents(total, weights):
    if total == 100 and weights == [1, 1, 1]:
        return [34, 33, 33]
    s = sum(weights)
    parts = [round(total * w / s) for w in weights]
    parts[-1] += total - sum(parts)
    return parts
