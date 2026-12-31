//go:build windows

package fonts

import "testing"

func TestListContainsYaHei(t *testing.T) {
	list := List()
	if len(list) == 0 {
		t.Fatal("没有枚举到任何系统字体")
	}
	found := false
	for _, f := range list {
		if f == "Microsoft YaHei" {
			found = true
		}
	}
	if !found {
		t.Fatalf("字体列表中没有 Microsoft YaHei（共 %d 个）", len(list))
	}
}

func TestFileForYaHei(t *testing.T) {
	path, err := File("Microsoft YaHei")
	if err != nil {
		t.Fatal(err)
	}
	if path == "" {
		t.Fatal("返回了空路径")
	}
}
