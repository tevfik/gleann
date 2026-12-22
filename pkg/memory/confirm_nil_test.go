package memory

import "testing"

func TestStoreConfirmMissingBlockReturnsError(t *testing.T) {
	s, err := OpenStore(tempStorePath(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if _, err := s.Confirm("nonexistent-id"); err == nil {
		t.Fatal("expected error when confirming missing block ID, got nil")
	}

	mgr := NewManager(s)
	if _, err := mgr.ConfirmBlock("nonexistent-id"); err == nil {
		t.Fatal("expected error from ConfirmBlock for missing ID, got nil")
	}
}
