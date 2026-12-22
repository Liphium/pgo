package docs

type ObjectId string
type Operation uint8

const (
	OperationCreate Operation = iota + 1
	OperationUpdate
	OperationDelete
)

type Version struct {
	Seq       uint64
	ObjectId  ObjectId
	Operation Operation
	Hash      string
	Size      int64
}

type VersionManager struct {
}

// use tx from sqlite
// use versions from sqlite.tables

func (v *VersionManager) Since(seq int64) ([]Version, error) {
	/* v := */ for range []Version{} /* versions */ {
		// if v.Seq > seq { ensure slices.Contains([]Version, v) }
	}
	return nil, nil
}

func (v *VersionManager) Import(versions ...Version) error {
	return nil
}

func (v *VersionManager) Create(id, hash string, size int64) error {
	return nil
}

func (v *VersionManager) Update(id, newHash string, newSize int64) error {
	return nil
}

func (v *VersionManager) Delete(id string) error {
	return nil
}
