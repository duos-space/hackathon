package main

import "testing"

func TestReleaseRejectsUnsafeConfigurationBeforeConnecting(t *testing.T) {
	t.Setenv("RELEASE_TARGET", "")
	t.Setenv("RELEASE_CATALOG", "demo-v1")
	if checkRelease(nil, nil) == nil {
		t.Fatal("пустой стенд принят")
	}
	t.Chdir("../..")
	versions, err := loadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELEASE_CATALOG", versions.CurrentVersion())
	t.Setenv("DB_HOST", "db")
	t.Setenv("DB_PORT", "3306")
	t.Setenv("DB_TLS", "false")
	for _, target := range []string{"northflank", "unknown"} {
		t.Setenv("RELEASE_TARGET", target)
		if checkRelease(nil, versions) == nil {
			t.Errorf("некорректная конфигурация %s принята", target)
		}
	}
	t.Setenv("RELEASE_TARGET", "yandex")
	t.Setenv("DB_HOST", "outside")
	if checkRelease(nil, versions) == nil {
		t.Fatal("на ВМ разрешен внешний хост")
	}
	t.Setenv("DB_HOST", "db")
	t.Setenv("RELEASE_CATALOG", "missing")
	if checkRelease(nil, versions) == nil || checkRelease(nil, nil) == nil {
		t.Fatal("не проверена версия каталога")
	}
}
