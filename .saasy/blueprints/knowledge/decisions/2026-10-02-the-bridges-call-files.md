---
status: intact
layer: framework
keeps-guarantee: yes
---

# How a bridge call is written, signed, and read

*Status: intact.*

**Decision:**

1. A call carries no run token but an HMAC made with the token over the call's ID, tool, and arguments (`bridge.Call.Sign`), which the broker, holding the token, makes again and compares in constant time.
2. A call is one file, written whole under a temporary name and renamed into place in the bridge's `calls/` folder, which the broker polls.
3. A call file holds the arguments as a string, and the HMAC is made over the bytes that string gives back. Arguments that are not valid UTF-8 are refused by the proxy before anything is written, and a call file in the earlier form, the arguments as JSON inside JSON, is not a call.
4. The broker takes the arguments only when they are exactly one JSON value.

**Why:**

- The call files stay after the run as its record, and a record holds no secret.
- Written as JSON inside JSON, the arguments were rewritten by the encoder, `<`, `>`, and `&` escaped and white space dropped, so the broker checked other bytes than were signed and refused the call as unsigned. A string is read back byte for byte, and a text encoder would replace the bytes that are not UTF-8.
- The search for the run's secrets and the tool must read the same thing, and with anything after the first value they did not.
- Polling makes a call a fraction of a second slower than a socket would, against a commit and a push for every write.

**Rejected:**

- Signing a canonical re-encoding of the arguments on both sides: two encoders that must agree for ever.
