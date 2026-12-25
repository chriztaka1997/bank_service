package service

import "uuid"

func newID() string { return uuid.NewV7().String() }
