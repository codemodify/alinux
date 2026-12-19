package secureboot

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"math/big"
	"slices"
)

// The PKCS #7 signatures firmware checks: Authenticode on EFI programs, and the
// signature on an authenticated variable.

var (
	oidData          = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidSignedData    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidContentType   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 3}
	oidMessageDigest = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 4}
	oidRSA           = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}
	oidSHA256        = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	oidIndirectData  = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 2, 1, 4}
	oidSpOpusInfo    = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 2, 1, 12}
	oidPEImageData   = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 2, 1, 15}
	asn1Null         = asn1.RawValue{Tag: asn1.TagNull}
	sha256Algorithm  = algorithm{Algorithm: oidSHA256, Parameters: asn1Null}
	rsaAlgorithm     = algorithm{Algorithm: oidRSA, Parameters: asn1Null}
	emptyPEImageData = []byte{0x30, 0x09, 0x03, 0x01, 0x00, 0xa0, 0x04, 0xa2, 0x02, 0x80, 0x00}
	emptySpOpusInfo  = []byte{0x30, 0x00}
)

type algorithm struct {
	Algorithm  asn1.ObjectIdentifier
	Parameters asn1.RawValue `asn1:"optional"`
}

type contentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"optional"` // [0] EXPLICIT, made by explicit()
}

type issuerAndSerial struct {
	Issuer asn1.RawValue
	Serial *big.Int
}

type signerInfo struct {
	Version            int
	IssuerAndSerial    issuerAndSerial
	DigestAlgorithm    algorithm
	SignedAttributes   asn1.RawValue `asn1:"optional,tag:0"`
	SignatureAlgorithm algorithm
	Signature          []byte
}

type signedData struct {
	Version          int
	DigestAlgorithms []algorithm `asn1:"set"`
	ContentInfo      contentInfo
	Certificates     asn1.RawValue
	SignerInfos      []signerInfo `asn1:"set"`
}

type attribute struct {
	Type   asn1.ObjectIdentifier
	Values asn1.RawValue
}

// set is the DER of a SET OF the elements, sorted as DER wants.
func set(elements [][]byte) asn1.RawValue {
	slices.SortFunc(elements, bytes.Compare)
	return asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true, Bytes: bytes.Join(elements, nil)}
}

// signed wraps content of the given type, signed by k, in a ContentInfo. With
// attributes, the signature is over them and they carry content's digest, as
// Authenticode wants; without, it is over content itself. A detached signature
// leaves content out.
func signed(k Key, contentType asn1.ObjectIdentifier, content []byte, attributes, detached bool) ([]byte, error) {
	toSign := content
	var signedAttributes asn1.RawValue
	if attributes {
		digest := sha256.Sum256(content)
		var parts [][]byte
		for _, a := range []struct {
			oid   asn1.ObjectIdentifier
			value any
		}{{oidContentType, contentType}, {oidMessageDigest, digest[:]}, {oidSpOpusInfo, asn1.RawValue{FullBytes: emptySpOpusInfo}}} {
			value, err := asn1.Marshal(a.value)
			if err != nil {
				return nil, err
			}
			der, err := asn1.Marshal(attribute{Type: a.oid, Values: set([][]byte{value})})
			if err != nil {
				return nil, err
			}
			parts = append(parts, der)
		}
		all := set(parts)
		// Signed as a SET, carried as [0] IMPLICIT.
		der, err := asn1.Marshal(all)
		if err != nil {
			return nil, err
		}
		toSign = der
		signedAttributes = asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: all.Bytes}
	}
	digest := sha256.Sum256(toSign)
	signature, err := k.Signer.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		return nil, err
	}
	inner := contentInfo{ContentType: contentType}
	if !detached {
		// The content goes in whole: for Authenticode, a SEQUENCE whose value
		// bytes are what the digest is of.
		inner.Content = explicit(sequence(content))
	}
	sd := signedData{Version: 1, DigestAlgorithms: []algorithm{sha256Algorithm}, ContentInfo: inner,
		Certificates: asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: k.Cert.Raw},
		SignerInfos: []signerInfo{{Version: 1,
			IssuerAndSerial:    issuerAndSerial{Issuer: asn1.RawValue{FullBytes: k.Cert.RawIssuer}, Serial: k.Cert.SerialNumber},
			DigestAlgorithm:    sha256Algorithm,
			SignedAttributes:   signedAttributes,
			SignatureAlgorithm: rsaAlgorithm,
			Signature:          signature}}}
	if !attributes {
		sd.SignerInfos[0].SignedAttributes = asn1.RawValue{}
	}
	body, err := asn1.Marshal(sd)
	if err != nil {
		return nil, err
	}
	return asn1.Marshal(contentInfo{ContentType: oidSignedData, Content: explicit(body)})
}

// explicit is der under the tag [0] EXPLICIT; encoding/asn1 writes a RawValue as it
// is and would leave the tag out.
func explicit(der []byte) asn1.RawValue {
	return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: der}
}

// sequence is value wrapped as a DER SEQUENCE.
func sequence(value []byte) []byte {
	der, _ := asn1.Marshal(asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSequence, IsCompound: true, Bytes: value})
	return der
}

// indirectData is the value of Authenticode's SpcIndirectDataContent for a PE image
// with the given SHA-256 digest: what the signature's digest is of.
func indirectData(digest []byte) ([]byte, error) {
	data, err := asn1.Marshal(struct {
		Type  asn1.ObjectIdentifier
		Value asn1.RawValue
	}{oidPEImageData, asn1.RawValue{FullBytes: emptyPEImageData}})
	if err != nil {
		return nil, err
	}
	info, err := asn1.Marshal(struct {
		Algorithm algorithm
		Digest    []byte
	}{sha256Algorithm, digest})
	if err != nil {
		return nil, err
	}
	return append(data, info...), nil
}
