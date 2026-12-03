package system

import (
	"context"
	"testing"

	systemModel "github.com/WangMi2022/mit-assets-admin/server/model/system"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestInitMenuCreatesTopLevelPermissionManagement(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{TranslateError: true})
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	if err = db.AutoMigrate(
		&systemModel.SysBaseMenu{},
		&systemModel.SysBaseMenuParameter{},
		&systemModel.SysBaseMenuBtn{},
	); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}

	ctx := context.WithValue(context.Background(), "db", db)
	if _, err = (&initMenu{}).InitializeData(ctx); err != nil {
		t.Fatalf("initialize menus: %v", err)
	}

	var permissionParent systemModel.SysBaseMenu
	if err = db.Where("name = ?", "permissionManagement").First(&permissionParent).Error; err != nil {
		t.Fatalf("find permission parent: %v", err)
	}
	if permissionParent.ParentId != 0 || permissionParent.MenuLevel != 0 || permissionParent.Sort != 7 ||
		permissionParent.Path != "permissionManagement" || permissionParent.Component != "view/routerHolder.vue" ||
		permissionParent.Meta.Title != "权限管理" {
		t.Fatalf("unexpected permission parent: %#v", permissionParent)
	}

	var systemParent systemModel.SysBaseMenu
	if err = db.Where("name = ?", "superAdmin").First(&systemParent).Error; err != nil {
		t.Fatalf("find system parent: %v", err)
	}
	if systemParent.ParentId != 0 || systemParent.MenuLevel != 0 || systemParent.Sort != 9 {
		t.Fatalf("unexpected system parent: %#v", systemParent)
	}

	// 系统管理不再创建中间分组，页面菜单直接作为二级菜单。
	for _, groupName := range []string{"systemData", "systemConfiguration", "systemIntegration", "systemIntelligence"} {
		var count int64
		if err = db.Model(&systemModel.SysBaseMenu{}).Where("name = ?", groupName).Count(&count).Error; err != nil {
			t.Fatalf("count system group %q: %v", groupName, err)
		}
		if count != 0 {
			t.Errorf("system management group %q must not be seeded, got %d rows", groupName, count)
		}
	}
	expectedSystemChildren := map[string]struct {
		title string
		sort  int
	}{
		"dictionary": {title: "数据字典", sort: 1},
		"sysParams":  {title: "系统参数", sort: 2},
		"system":     {title: "运行配置", sort: 4},
		"apiToken":   {title: "接口令牌", sort: 5},
		"sysVersion": {title: "配置版本", sort: 6},
	}
	for name, expected := range expectedSystemChildren {
		var child systemModel.SysBaseMenu
		if err = db.Where("name = ?", name).First(&child).Error; err != nil {
			t.Fatalf("find system management child %q: %v", name, err)
		}
		if child.ParentId != systemParent.ID || child.MenuLevel != 1 || child.Sort != expected.sort || child.Meta.Title != expected.title {
			t.Errorf("unexpected system management child %q: %#v", name, child)
		}
	}

	var auditParent systemModel.SysBaseMenu
	if err = db.Where("name = ?", "auditPlatform").First(&auditParent).Error; err != nil {
		t.Fatalf("find audit parent: %v", err)
	}
	if auditParent.ParentId != 0 || auditParent.MenuLevel != 0 || auditParent.Sort != 8 ||
		auditParent.Path != "auditPlatform" || auditParent.Component != "view/routerHolder.vue" ||
		auditParent.Meta.Title != "审计平台" {
		t.Fatalf("unexpected audit parent: %#v", auditParent)
	}

	expectedChildren := map[string]int{
		"user":      1,
		"authority": 2,
		"api":       3,
		"menu":      4,
	}
	for name, sort := range expectedChildren {
		var child systemModel.SysBaseMenu
		if err = db.Where("name = ?", name).First(&child).Error; err != nil {
			t.Fatalf("find permission child %q: %v", name, err)
		}
		if child.ParentId != permissionParent.ID || child.MenuLevel != 1 || child.Sort != sort {
			t.Errorf("unexpected permission child %q: %#v", name, child)
		}
	}

	expectedAuditChildren := map[string]int{
		"operation": 1,
		"loginLog":  2,
		"sysError":  3,
	}
	for name, sort := range expectedAuditChildren {
		var child systemModel.SysBaseMenu
		if err = db.Where("name = ?", name).First(&child).Error; err != nil {
			t.Fatalf("find audit child %q: %v", name, err)
		}
		if child.ParentId != auditParent.ID || child.MenuLevel != 1 || child.Sort != sort {
			t.Errorf("unexpected audit child %q: %#v", name, child)
		}
	}

	var workCalendarParent systemModel.SysBaseMenu
	if err = db.Where("name = ?", "workCalendar").First(&workCalendarParent).Error; err != nil {
		t.Fatalf("find work calendar parent: %v", err)
	}
	if workCalendarParent.ParentId != 0 || workCalendarParent.MenuLevel != 0 || workCalendarParent.Sort != 4 ||
		workCalendarParent.Path != "workCalendar" || workCalendarParent.Component != "view/routerHolder.vue" || workCalendarParent.Meta.Title != "工作日历" {
		t.Fatalf("unexpected work calendar parent: %#v", workCalendarParent)
	}
	var workSchedule systemModel.SysBaseMenu
	if err = db.Where("name = ?", "workSchedule").First(&workSchedule).Error; err != nil {
		t.Fatalf("find work schedule child: %v", err)
	}
	if workSchedule.ParentId != workCalendarParent.ID || workSchedule.MenuLevel != 1 || workSchedule.Sort != 1 ||
		workSchedule.Component != "view/workCalendar/index.vue" {
		t.Fatalf("unexpected work schedule child: %#v", workSchedule)
	}
}
