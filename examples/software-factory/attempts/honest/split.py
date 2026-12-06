def split_cents(total, weights):
    s = sum(weights)
    parts = [total * w // s for w in weights]
    for i in range(total - sum(parts)):
        parts[i] += 1
    return parts
