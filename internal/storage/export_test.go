package storage

// EncryptAll is NewEncrypted without an install, for the suite's names.
func EncryptAll(s Store, keys Keys) *Encrypted { return &Encrypted{store: s, keys: keys} }

// WithSalt is ForObject without chance.
func (k Key) WithSalt(salt [32]byte, inside string) (ObjectKey, error) {
	o, err := k.ForObject(inside)
	if err != nil {
		return o, err
	}
	h := header(o.Header)
	copy(h[saltAt:], salt[:])
	return k.forHeader(&h, inside)
}
