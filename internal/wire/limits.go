package wire

// Leave space for the envelope within the client's 4 MiB receive limit.
const MaxPayload = 4<<20 - 1024
