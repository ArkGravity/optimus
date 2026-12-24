package models_test

import (
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"

	"github.com/ArkGravity/optimus/internal/models"
)

// TestTagsObservedNotPersisted pins that the collector evidence flag is memory
// only: GORM maps no column for it and JSON never carries it, while the
// persisted evidence is the tags_observed_at timestamp.
func TestTagsObservedNotPersisted(t *testing.T) {
	targets := []any{
		&models.AWSInstance{}, &models.AWSVPC{}, &models.AWSSubnet{}, &models.AWSSecurityGroup{}, &models.AWSDatabase{},
		&models.AliyunInstance{}, &models.AliyunVPC{}, &models.AliyunVSwitch{}, &models.AliyunSecurityGroup{}, &models.AliyunDatabase{},
		&models.GCPInstance{}, &models.GCPDatabase{},
	}
	for _, target := range targets {
		name := reflect.TypeOf(target).Elem().Name()
		t.Run(name, func(t *testing.T) {
			parsed, err := schema.Parse(target, &sync.Map{}, schema.NamingStrategy{})
			require.NoError(t, err)
			for _, field := range parsed.Fields {
				require.NotEqual(t, "tags_observed", field.DBName)
			}
			require.Nil(t, parsed.LookUpField("tags_observed"))
			require.Contains(t, parsed.DBNames, "tags_observed_at")
			field := reflect.ValueOf(target).Elem().FieldByName("TagsObserved")
			require.True(t, field.IsValid(), "model lacks TagsObserved")
			require.Equal(t, reflect.Bool, field.Kind())
			field.SetBool(true)
			raw, err := json.Marshal(target)
			require.NoError(t, err)
			require.NotContains(t, string(raw), `"TagsObserved"`)
		})
	}
}
