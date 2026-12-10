package chaincode

import (
	"errors"
	"iter"

	"github.com/hyperledger/fabric-chaincode-go/v2/shim"
)

type stateKV struct {
	stub     shim.ChaincodeStubInterface
	paginate bool
}

func (s stateKV) Get(key string) ([]byte, error) {
	b, err := s.stub.GetState(key)
	if len(b) == 0 {
		return nil, err
	}
	return b, err
}

func (s stateKV) Put(key string, value []byte) error { return s.stub.PutState(key, value) }

func (s stateKV) Key(objectType string, attrs ...string) (string, error) {
	return s.stub.CreateCompositeKey(objectType, attrs)
}

func (s stateKV) Scan(objectType string, attrs ...string) (iter.Seq2[[]byte, error], error) {
	it, next, err := s.page(objectType, attrs, "")
	if err != nil {
		return nil, err
	}
	return func(yield func([]byte, error) bool) {
		for yieldPage(it, yield) && next != "" {
			bookmark := next
			it, next, err = s.page(objectType, attrs, bookmark)
			if err != nil {
				yield(nil, err)
				return
			}
			if next == bookmark {
				defer it.Close()
				yield(nil, errors.New("query bookmark did not advance"))
				return
			}
		}
	}, nil
}

func (s stateKV) page(objectType string, attrs []string, bookmark string) (shim.StateQueryIteratorInterface, string, error) {
	if !s.paginate {
		it, err := s.stub.GetStateByPartialCompositeKey(objectType, attrs)
		return it, "", err
	}
	const pageSize = 100
	it, meta, err := s.stub.GetStateByPartialCompositeKeyWithPagination(objectType, attrs, pageSize, bookmark)
	return it, meta.GetBookmark(), err
}

func yieldPage(it shim.StateQueryIteratorInterface, yield func([]byte, error) bool) bool {
	defer it.Close()
	for it.HasNext() {
		kv, err := it.Next()
		if err != nil {
			yield(nil, err)
			return false
		}
		if !yield(kv.Value, nil) {
			return false
		}
	}
	return true
}
